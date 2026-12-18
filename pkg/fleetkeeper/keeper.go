// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetkeeper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskbin"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/fleetkeepalive"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// ExecResult is one finished child process.
type ExecResult struct {
	Stdout string
	Stderr string
	Code   int
}

// Exec runs one child process. A non-zero exit is a result, not an error; an
// error is a child that could not start or ran out of time (the context error).
type Exec func(ctx context.Context, name string, args ...string) (ExecResult, error)

// Restarter runs one claude-wrapper restart call: the argv after the binary.
type Restarter func(ctx context.Context, args ...string) (ExecResult, error)

// Keepalive answers the `fleet-keepalive` probe: stdout and exit code.
type Keepalive func(ctx context.Context, ledger string) (string, int, error)

// Liveness runs one `manager-liveness` invocation: stdout, stderr, exit code.
type Liveness func(ctx context.Context, args ...string) (string, string, int, error)

// Keeper is one `fleet-keeper` invocation. Build it with New and replace the
// injectable parts a caller needs to control.
type Keeper struct {
	// Config names the state directories.
	Config Config
	// Now is the clock; `--now` overrides it per run.
	Now libtime.CurrentDateTimeGetter
	// Keepalive is the staleness probe; nil runs pkg/fleetkeepalive in-process.
	Keepalive Keepalive
	// StandDown answers `manager-liveness --state`; nil runs it in-process.
	StandDown Liveness
	// Workers is the live-worker lister the in-process runner uses. Nil leaves the
	// runner's own default, which is the Python exec.
	//
	// It is injected rather than built here because `pkg` imports this package, so
	// this one cannot import `pkg` to reach the Go lister without a cycle.
	Workers managerliveness.LiveWorkerLister
	// Exec runs liveness-oracle.py and the attention-ask post child.
	Exec Exec
	// PollCard runs the in-process attention-ask poll for one card and returns its
	// stdout; nil means pkg/attentionaskpoll against the configured store.
	PollCard func(ctx context.Context, itemID string, answeredAt bool) string
	// Restart runs the answer-gated restart: the claude-wrapper argv after the
	// binary. Nil execs Config.WrapperBin.
	Restart Restarter
	// Err receives argument errors. Nil is io.Discard.
	Err io.Writer
}

// New builds a Keeper over the process environment with the default effects.
func New() *Keeper {
	keeper := &Keeper{
		Config: ConfigFromEnv(os.LookupEnv),
		Now:    libtime.NewCurrentDateTime(),
		Err:    os.Stderr,
	}
	return keeper
}

func (k *Keeper) keepalive(ctx context.Context, ledger string) (string, int, error) {
	if k.Keepalive != nil {
		return k.Keepalive(ctx, ledger)
	}
	var out bytes.Buffer
	var args []string
	if ledger != "" {
		args = []string{"--ledger", ledger}
	}
	code := (&fleetkeepalive.Runner{Out: &out}).Run(ctx, args)
	return out.String(), code, nil
}

func (k *Keeper) standDownRun(ctx context.Context, args ...string) (string, string, int, error) {
	if k.StandDown != nil {
		return k.StandDown(ctx, args...)
	}
	var out, errOut bytes.Buffer
	code := managerliveness.NewRunner(&out, &errOut,
		managerliveness.WithWorkers(k.Workers)).Run(ctx, args)
	return out.String(), errOut.String(), code, nil
}

func (k *Keeper) exec(ctx context.Context, name string, args ...string) (ExecResult, error) {
	if k.Exec != nil {
		return k.Exec(ctx, name, args...)
	}
	return DefaultExec(ctx, name, args...)
}

func (k *Keeper) restart(ctx context.Context, args ...string) (ExecResult, error) {
	if k.Restart != nil {
		return k.Restart(ctx, args...)
	}
	return k.exec(ctx, k.Config.WrapperBin, args...)
}

// DefaultExec runs a child with os/exec.
func DefaultExec(ctx context.Context, name string, args ...string) (ExecResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	result := ExecResult{Stdout: out.String(), Stderr: errOut.String()}
	if err == nil {
		return result, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, ctxErr
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.Code = exitErr.ExitCode()
		return result, nil
	}
	return result, err
}

// run is one tick's state.
type run struct {
	k   *Keeper
	ctx context.Context
	out strings.Builder
	cfg Config
	// now is this run's clock reading — the `--now` override when given.
	now float64
}

// Run parses args (`--ledger PATH`, `--now EPOCH`), runs one tick and returns what
// the script printed on stdout and its exit code.
func (k *Keeper) Run(ctx context.Context, args []string) (string, int) {
	ledger := ""
	var nowArg *float64
	fleetSessionOnly := false
	for index := 0; index < len(args); index++ {
		name, value, hasValue := strings.Cut(args[index], "=")
		if name == "--fleet-session" {
			fleetSessionOnly = true
			continue
		}
		if name != "--ledger" && name != "--now" {
			return k.usageFail(fmt.Sprintf("unrecognized arguments: %s", args[index]))
		}
		if !hasValue {
			if index+1 >= len(args) {
				return k.usageFail(fmt.Sprintf("argument %s: expected one argument", name))
			}
			index++
			value = args[index]
		}
		if name == "--ledger" {
			ledger = value
			continue
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return k.usageFail(fmt.Sprintf("argument --now: invalid float value: '%s'", value))
		}
		nowArg = &parsed
	}
	now := 0.0
	if nowArg != nil {
		now = *nowArg
	} else {
		clock := k.Now
		if clock == nil {
			clock = libtime.NewCurrentDateTime()
		}
		now = float64(clock.Now().Time().UnixNano()) / 1e9
	}
	state := &run{k: k, ctx: ctx, cfg: k.Config, now: now}
	if fleetSessionOnly {
		// `--fleet-session`: the newest registered fleet manager's session id, or a
		// non-zero exit when none is registered. The read keeper-census.py used to
		// import from the Python module.
		sid := state.fleetSession()
		if sid == "" {
			return "", 1
		}
		return sid + "\n", 0
	}
	code := state.main(ledger, now)
	return state.out.String(), code
}

func (k *Keeper) usageFail(message string) (string, int) {
	if k.Err != nil {
		fmt.Fprintln(k.Err, "usage: fleet-keeper [-h] [--ledger LEDGER] [--now NOW] [--fleet-session]")
		fmt.Fprintf(k.Err, "fleet-keeper: error: %s\n", message)
	}
	return "", 2
}

// ---- small helpers ----

func (s *run) logLine(line string, now float64) {
	stamp := time.Unix(int64(math.Floor(now)), 0).UTC().Format("2006-01-02T15:04:05Z")
	if err := os.MkdirAll(s.cfg.StateDir, 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(s.cfg.keeperLog(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.WriteString(stamp + "\t" + line + "\n")
}

// logNow is `log(line)` with no `now`: the run's own clock reading, so a
// `--now` override stamps every line of the run consistently.
func (s *run) logNow(line string) {
	s.logLine(line, s.now)
}

func (s *run) report(word, sentence string, now float64) {
	s.out.WriteString(word + "\n")
	s.out.WriteString(sentence + "\n")
	s.logLine(word+" — "+sentence, now)
}

func card(item string) string {
	if item == "" {
		return ""
	}
	return " (card " + item + ")"
}

func day(now float64) string {
	return time.Unix(int64(math.Floor(now)), 0).UTC().Format("20060102")
}

func clock(epoch float64) string {
	return time.Unix(int64(math.Floor(epoch)), 0).UTC().Format("15:04:05Z")
}

func writeJSONAtomic(path string, dir string, value any) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		return false
	}
	return true
}

func removeFile(path string) bool {
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return true
	}
	return false
}

// pySplitlines is Python's `str.splitlines()` for the separators that matter.
func pySplitlines(text string) []string {
	var lines []string
	var current strings.Builder
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\r':
			lines = append(lines, current.String())
			current.Reset()
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			lines = append(lines, current.String())
			current.Reset()
		default:
			current.WriteRune(char)
		}
	}
	if current.Len() > 0 {
		lines = append(lines, current.String())
	}
	return lines
}

func number(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	}
	return 0, false
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	case bool:
		return typed
	case float64:
		return typed != 0
	case map[string]any:
		return len(typed) > 0
	case []any:
		return len(typed) > 0
	}
	return true
}

// equal is Python `==` for the JSON scalars the records hold.
func equal(left, right any) bool {
	leftNum, leftIsNum := number(left)
	rightNum, rightIsNum := number(right)
	if leftIsNum && rightIsNum {
		return leftNum == rightNum
	}
	leftStr, leftIsStr := left.(string)
	rightStr, rightIsStr := right.(string)
	if leftIsStr && rightIsStr {
		return leftStr == rightStr
	}
	return left == nil && right == nil
}

func short(sid string) string {
	runes := []rune(sid)
	if len(runes) > 8 {
		return string(runes[:8])
	}
	return sid
}

// ---- the probes ----

// verdict is `(word, detail)` from the fleet-keepalive probe, the ONLY staleness
// input. ⚠️ The word and the exit code must AGREE; any disagreement is `unknown`.
func (s *run) verdict(ledger string) (string, string) {
	probeCtx, cancel := context.WithTimeout(s.ctx, ProbeTimeout)
	defer cancel()
	stdout, code, err := s.k.keepalive(probeCtx, ledger)
	if err != nil {
		return "unknown", "the fleet-keepalive probe could not be run"
	}
	lines := pySplitlines(stdout)
	word := ""
	if len(lines) > 0 {
		word = strings.TrimSpace(lines[0])
	}
	want, known := map[string]int{"ok": 0, "stale": 10, "unknown": 2}[word]
	if !known || want != code {
		return "unknown", fmt.Sprintf("the fleet-keepalive probe answered %s with exit %d", pyRepr(word), code)
	}
	detail := ""
	if len(lines) > 1 {
		detail = strings.TrimSpace(lines[1])
	}
	return word, detail
}

// pyRepr is Python's `repr` of a str, for the characters a verdict word can hold.
func pyRepr(text string) string {
	quote := "'"
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = `"`
	}
	var builder strings.Builder
	builder.WriteString(quote)
	for _, char := range text {
		switch {
		case string(char) == quote:
			builder.WriteString(`\` + quote)
		case char == '\\':
			builder.WriteString(`\\`)
		case char == '\n':
			builder.WriteString(`\n`)
		case char == '\r':
			builder.WriteString(`\r`)
		case char == '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(char)
		}
	}
	builder.WriteString(quote)
	return builder.String()
}

// standDown is "STOPPED" when the fleet loop was stood down on purpose, "running"
// otherwise and "" when that cannot be read.
func (s *run) standDown() string {
	probeCtx, cancel := context.WithTimeout(s.ctx, ProbeTimeout)
	defer cancel()
	stdout, _, code, err := s.k.standDownRun(probeCtx, "--state", "--subject", Subject, "--branch", Branch)
	if err != nil {
		return ""
	}
	token := ""
	if lines := pySplitlines(stdout); len(lines) > 0 {
		token = strings.TrimSpace(strings.SplitN(lines[0], "\t", 2)[0])
	}
	known := false
	for _, state := range managerStates {
		if state == token {
			known = true
		}
	}
	if code != 0 || !known {
		return ""
	}
	if token == "STOPPED" {
		return "STOPPED"
	}
	return "running"
}

var livenessByExit = map[int]string{0: "LIVE", 1: "ABSENT", 2: "UNKNOWN", 3: "AMBIGUOUS", 4: "MALFORMED"}

// liveness is LIVE / ABSENT / UNKNOWN / AMBIGUOUS / MALFORMED, from the EXIT CODE
// of this binary's `liveness-oracle --check` subcommand, never its text.
func (s *run) liveness(sid string) string {
	probeCtx, cancel := context.WithTimeout(s.ctx, ProbeTimeout)
	defer cancel()
	wrapper, err := os.Executable()
	if err != nil {
		return "UNKNOWN"
	}
	result, err := s.k.exec(probeCtx, wrapper, "liveness-oracle", "--check", sid)
	if err != nil {
		return "UNKNOWN"
	}
	if verdict, ok := livenessByExit[result.Code]; ok {
		return verdict
	}
	return "UNKNOWN"
}

// fleetSession is the NEWEST registered fleet manager's session id, or "".
func (s *run) fleetSession() string {
	entries, err := os.ReadDir(s.cfg.RegisterDir)
	if err != nil {
		return ""
	}
	newest := ""
	var newestTime time.Time
	found := false
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(s.cfg.RegisterDir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var record any
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		fields, ok := record.(map[string]any)
		if !ok {
			continue
		}
		subject, _ := fields["subject"].(string)
		branch, _ := fields["branch"].(string)
		if strings.TrimSpace(subject) != Subject || strings.TrimSpace(branch) != Branch {
			continue
		}
		if !found || info.ModTime().After(newestTime) {
			found, newestTime, newest = true, info.ModTime(), strings.TrimSuffix(name, ".json")
		}
	}
	return newest
}

// ---- state ----

type record = map[string]any

func (s *run) loadLapse() record {
	raw, err := os.ReadFile(s.cfg.lapse())
	if err != nil {
		return nil
	}
	var rec record
	if json.Unmarshal(raw, &rec) != nil || rec == nil {
		return nil
	}
	if _, ok := number(rec["since"]); !ok {
		return nil
	}
	return rec
}

func (s *run) saveLapse(rec record) bool {
	return writeJSONAtomic(s.cfg.lapse(), s.cfg.StateDir, rec)
}

func (s *run) loadEpisodes() map[string]record {
	raw, err := os.ReadFile(s.cfg.episodes())
	if err != nil {
		return map[string]record{}
	}
	var generic map[string]any
	if json.Unmarshal(raw, &generic) != nil || generic == nil {
		return map[string]record{}
	}
	episodes := map[string]record{}
	for key, value := range generic {
		if fields, ok := value.(map[string]any); ok {
			episodes[key] = fields
		} else {
			// A non-dict episode is kept as an unusable marker, never dropped.
			episodes[key] = record{}
		}
	}
	return episodes
}

func (s *run) saveEpisodes(episodes map[string]record) bool {
	return writeJSONAtomic(s.cfg.episodes(), s.cfg.StateDir, episodes)
}

// ---- cards ----

// notify posts one attention card and returns its item id, or "" when the post
// failed. ⚠️ An explicit producer is mandatory: a launchd job has no Claude session.
func (s *run) notify(dedupKey, payload string, options []string, context string) string {
	argv := []string{
		"post",
		"--producer-id", ProducerID, "--producer-kind", "cron",
		"--dedup-key", dedupKey, "--payload", payload,
	}
	if context != "" {
		argv = append(argv, "--context", context)
	}
	for _, option := range options {
		argv = append(argv, "--option", option)
	}
	probeCtx, cancel := contextWithProbeTimeout(s.ctx)
	defer cancel()
	result, err := s.k.exec(probeCtx, attentionaskbin.Bin(), argv...)
	if err != nil {
		s.logNow("notify failed: " + err.Error())
		return ""
	}
	for _, line := range pySplitlines(result.Stdout) {
		if strings.HasPrefix(line, "ITEM_ID:") {
			_, value, _ := strings.Cut(line, ":")
			return strings.TrimSpace(value)
		}
	}
	s.logNow(fmt.Sprintf("notify failed: exit %d; %s", result.Code, postFailureDetail(result)))
	return ""
}

func contextWithProbeTimeout(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, ProbeTimeout)
}

// postFailureDetail is the last line attention-ask printed, so a failed post names
// its own reason.
func postFailureDetail(result ExecResult) string {
	for _, stream := range []string{result.Stderr, result.Stdout} {
		text := strings.TrimSpace(stream)
		if text != "" {
			lines := pySplitlines(text)
			return lines[len(lines)-1]
		}
	}
	return "no output"
}

var rfc3339 = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$`)

// parseRFC3339 is epoch seconds for an RFC 3339 time with any fraction length, or
// ok=false.
func parseRFC3339(stamp string) (float64, bool) {
	match := rfc3339.FindStringSubmatch(stamp)
	if match == nil {
		return 0, false
	}
	frac := (match[2] + "000000")[:6]
	zone := match[3]
	if zone == "Z" {
		zone = "+00:00"
	}
	parsed, err := time.Parse("2006-01-02T15:04:05.000000-07:00", match[1]+"."+frac+zone)
	if err != nil {
		return 0, false
	}
	return float64(parsed.UnixNano()) / 1e9, true
}

// answerOf is `(option, answeredEpoch, hasAnswered)` for card item.
func (s *run) answerOf(item string) (string, float64, bool) {
	if item == "" {
		return "", 0, false
	}
	probeCtx, cancel := contextWithProbeTimeout(s.ctx)
	defer cancel()
	var stdout string
	if s.k.PollCard != nil {
		stdout = s.k.PollCard(probeCtx, item, true)
	} else {
		var out, errOut bytes.Buffer
		attentionaskpoll.Run(
			probeCtx, attentionaskpoll.ConfigFromEnv(), []string{item, "--answered-at"}, &out, &errOut)
		stdout = out.String()
	}
	option, answered, hasAnswered := "", 0.0, false
	for _, line := range pySplitlines(stdout) {
		switch {
		case strings.HasPrefix(line, "ANSWERED: option:"):
			parts := strings.SplitN(line, ":", 3)
			option = strings.TrimSpace(parts[2])
		case strings.HasPrefix(line, "ANSWERED_AT:"):
			_, value, _ := strings.Cut(line, ":")
			parsed, ok := parseRFC3339(strings.TrimSpace(value))
			if !ok {
				s.logNow(fmt.Sprintf("unparseable ANSWERED_AT for card %s: %s — the resume wait is "+
					"bounded from first sight instead", item, pyRepr(line)))
				answered, hasAnswered = 0, false
			} else {
				answered, hasAnswered = parsed, true
			}
		}
	}
	return option, answered, hasAnswered
}

func unmarshalAny(raw []byte, target *any) error {
	return json.Unmarshal(raw, target)
}
