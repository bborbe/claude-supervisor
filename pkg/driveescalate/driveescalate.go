// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveescalate is the Go port of `scripts/drive-escalate.py` — card a
// wait that has not moved for 24 h (the lifecycle's criterion challenge). It
// reads the declared waits, compares each against its own wait store (one card
// per stall, keyed on the observable pair), and renders the `STALE WAITS`
// block. It never closes, resumes or judges a session.
// Exit codes: 0 ok · 2 refused (the wait store or the reader could not be read).
package driveescalate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Refused is the exit code for a store or reader this script will not touch.
const Refused = 2

// DefaultThresholdSeconds is the 24 h the lifecycle page names.
const DefaultThresholdSeconds = 24 * 60 * 60

// ProducerID is the producer identity every card carries.
const ProducerID = "drive-escalate"

// ProducerKind is the producer kind every card carries.
const ProducerKind = "cron"

const (
	defaultWrapperPath = "/opt/homebrew/bin/claude-wrapper"
	probeTimeout       = 30 * time.Second
)

// Deps are the injectable seams; a nil field uses the real implementation.
type Deps struct {
	ReadWaits    func() ([]map[string]any, string)
	LiveSessions func() (map[string]bool, string)
	PostCard     func(row map[string]any, threshold int, askScript string) string
	Now          func() float64
}

func (d Deps) withDefaults() Deps {
	if d.ReadWaits == nil {
		d.ReadWaits = func() ([]map[string]any, string) { return ReadWaits(defaultRunner) }
	}
	if d.LiveSessions == nil {
		d.LiveSessions = func() (map[string]bool, string) { return LiveSessions(defaultRunner) }
	}
	if d.PostCard == nil {
		d.PostCard = PostCard
	}
	if d.Now == nil {
		d.Now = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	}
	return d
}

// RunnerResult is one subprocess outcome: stdout, stderr, exit code and a
// launch error (nil when the process ran).
type RunnerResult struct {
	Stdout string
	Stderr string
	Exit   int
	Err    error
}

func defaultRunner(argv []string, timeout time.Duration) RunnerResult {
	binary, args := os.Getenv("CLAUDE_WRAPPER_BIN"), argv
	if binary == "" {
		binary = defaultWrapperPath
	}
	if len(argv) > 0 && strings.Contains(argv[0], "/") {
		// An explicit script path (the --*-script seam): run it directly.
		binary, args = argv[0], argv[1:]
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, binary, args...) //nolint:gosec // fixed argv, configured wrapper path.
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	exit := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		exit, err = exitErr.ExitCode(), nil
	}
	return RunnerResult{Stdout: stdout.String(), Stderr: stderr.String(), Exit: exit, Err: err}
}

// ReadWaits reads the declared-wait detail records, returning a refusal reason
// instead of an error. An unreadable reader is never read as "no waits".
func ReadWaits(runner func(argv []string, timeout time.Duration) RunnerResult) ([]map[string]any, string) {
	return readWaitsWith([]string{"declared-wait", "--detail-json"}, runner)
}

// ReadWaitsScript is ReadWaits against an explicit reader command (the
// `--declared-wait-script` seam): the path is executed with `--detail-json`.
// It runs the path as a command; a `.py` path is not executed (no Python at
// runtime).
func ReadWaitsScript(script string, runner func(argv []string, timeout time.Duration) RunnerResult) ([]map[string]any, string) {
	return readWaitsWith([]string{script, "--detail-json"}, runner)
}

func readWaitsWith(argv []string, runner func(argv []string, timeout time.Duration) RunnerResult) ([]map[string]any, string) {
	if runner == nil {
		runner = defaultRunner
	}
	result := runner(argv, probeTimeout*2)
	if result.Err != nil {
		return nil, "declared-wait refused"
	}
	if result.Exit != 0 {
		message := strings.TrimSpace(result.Stderr)
		if message == "" {
			message = "declared-wait refused"
		}
		return nil, message
	}
	body := result.Stdout
	if body == "" {
		body = "[]"
	}
	var decoded any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		return nil, "declared-wait emitted unparseable JSON: " + err.Error()
	}
	list, ok := decoded.([]any)
	if !ok {
		return nil, fmt.Sprintf("declared-wait emitted %s, not a list", pyTypeName(decoded))
	}
	records := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if record, ok := item.(map[string]any); ok {
			records = append(records, record)
		}
	}
	return records, ""
}

// pyTypeName mirrors Python's `type(x).__name__` for the JSON value types the
// refusal messages name.
func pyTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case float64:
		return "float"
	case string:
		return "str"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// LoadStore reads the wait store as a map keyed by session id. Absent is empty;
// a corrupt store is a refusal, never an empty one.
func LoadStore(path string) (map[string]any, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, ""
		}
		return nil, fmt.Sprintf("%s exists but cannot be parsed (%s)", path, err.Error())
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Sprintf("%s exists but cannot be parsed (%s)", path, err.Error())
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("%s top level is %s, not an object", path, pyTypeName(decoded))
	}
	return object, ""
}

// SaveStore writes the store through a pid-suffixed tmp then rename, so a
// concurrent round cannot read a torn file.
func SaveStore(store map[string]any, path string) error {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ObservableKey is the dedup key: this declaration's `ts` paired with its
// `⏰ Ends:` text.
func ObservableKey(record map[string]any) string {
	ts, present := record["ts"]
	stamp := ""
	if present && ts != nil {
		if value, ok := ts.(float64); ok {
			stamp = pyFloatRepr(value)
		} else {
			stamp = fmt.Sprintf("%v", ts)
		}
	}
	ends, _ := record["ends"].(string)
	return stamp + "|" + ends
}

// pyFloatRepr mirrors Python's `repr(float(x))`: an integral float keeps its
// `.0` suffix; a non-integral float uses the shortest round-trip decimal in
// fixed notation while `1e-4 <= |x| < 1e16` (Python's repr switches to the
// exponent form outside that range, e.g. `1e+16`, `1e-05`).
func pyFloatRepr(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return strconv.FormatFloat(value, 'g', -1, 64)
	}
	if value == math.Trunc(value) && math.Abs(value) < 1e16 {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	shortest := strconv.FormatFloat(value, 'g', -1, 64)
	if strings.ContainsAny(shortest, "eE") && math.Abs(value) >= 1e-4 && math.Abs(value) < 1e16 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return shortest
}

// LiveSessions reads the live session ids with one `liveness-oracle --list`
// call. A failed list returns nil, never an empty set.
func LiveSessions(runner func(argv []string, timeout time.Duration) RunnerResult) (map[string]bool, string) {
	return liveSessionsWith([]string{"liveness-oracle", "--list"}, runner)
}

// LiveSessionsScript is LiveSessions against an explicit oracle command (the
// `--liveness-script` seam): the path is executed with `--list`.
func LiveSessionsScript(script string, runner func(argv []string, timeout time.Duration) RunnerResult) (map[string]bool, string) {
	return liveSessionsWith([]string{script, "--list"}, runner)
}

func liveSessionsWith(argv []string, runner func(argv []string, timeout time.Duration) RunnerResult) (map[string]bool, string) {
	if runner == nil {
		runner = defaultRunner
	}
	result := runner(argv, probeTimeout*4)
	if result.Err != nil {
		return nil, "liveness-oracle --list failed: " + result.Err.Error()
	}
	if result.Exit != 0 {
		message := strings.TrimSpace(result.Stderr)
		if message == "" {
			message = "liveness-oracle --list refused"
		}
		return nil, message
	}
	ids := map[string]bool{}
	for _, line := range strings.Split(result.Stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		token := fields[0]
		if token != "" && !strings.Contains(token, "=") && len(token) >= 8 {
			ids[token] = true
		}
	}
	return ids, ""
}

// IsAlive reports whether sid is in the live set, matching a full id or its
// 8-char prefix. nil when liveness is unknown.
func IsAlive(sid string, live map[string]bool) *bool {
	if sid == "" || live == nil {
		return nil
	}
	if live[sid] {
		value := true
		return &value
	}
	prefix := firstEight(sid)
	for other := range live {
		if strings.HasPrefix(other, prefix) {
			value := true
			return &value
		}
	}
	value := false
	return &value
}

func firstEight(text string) string {
	runes := []rune(text)
	if len(runes) > 8 {
		return string(runes[:8])
	}
	return text
}

// isoTime is Python's `datetime.fromtimestamp(epoch).astimezone().isoformat(timespec="seconds")`.
func isoTime(epoch float64) string {
	seconds := int64(math.Floor(epoch))
	return time.Unix(seconds, 0).In(time.Local).Format("2006-01-02T15:04:05-07:00")
}

// Disposition is one declaring session's escalation verdict.
func Disposition(record map[string]any, store map[string]any, now float64, threshold int, alive *bool) map[string]any {
	sid, _ := record["session_id"].(string)
	key := ObservableKey(record)
	prior, _ := store[sid].(map[string]any)
	waitCarded, _ := prior["wait_carded"].(string)
	waitObservable, _ := record["ends"].(string)
	row := map[string]any{"session_id": sid, "wait_observable": waitObservable, "wait_carded": waitCarded,
		"key": key, "action": "unreadable", "wait_since": "", "age_seconds": nil, "card": ""}
	stamp, ok := record["ts"].(float64)
	if !ok {
		return row
	}
	age := now - stamp
	row["wait_since"] = isoTime(stamp)
	row["age_seconds"] = age
	if age < float64(threshold) {
		row["action"] = "fresh"
		return row
	}
	if alive != nil && !*alive {
		row["action"] = "gone"
		return row
	}
	if alive == nil {
		return row
	}
	if waitCarded == key {
		row["action"] = "carded"
		return row
	}
	row["action"] = "escalate"
	return row
}

// CardPayload is the question the operator reads.
func CardPayload(row map[string]any, threshold int) string {
	hours := threshold / 3600
	sid, _ := row["session_id"].(string)
	observable, _ := row["wait_observable"].(string)
	if observable == "" {
		observable = "(none)"
	}
	since, _ := row["wait_since"].(string)
	return fmt.Sprintf(
		"Wait unchanged for %d h: session %s declares `⏰ Ends: %s` (since %s). "+
			"The observable has not moved, so this wait may never resolve.",
		hours, firstEight(sid), observable, since,
	)
}

// CardOptions are the two options that answer the card.
func CardOptions() []string {
	return []string{"keep waiting — the observable is still live", "re-scope — this wait is not going to resolve"}
}

// attentionAskBin resolves the attention-ask client.
func attentionAskBin() string {
	if override := strings.TrimSpace(os.Getenv("ATTENTION_ASK_BIN")); override != "" {
		return override
	}
	if found, err := exec.LookPath("attention-ask"); err == nil {
		return found
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "attention-ask")
}

// PostCard posts one attention card. Returns its item id, or "" when the post
// failed.
func PostCard(row map[string]any, threshold int, askScript string) string {
	binary := orDefault(askScript, attentionAskBin())
	sid, _ := row["session_id"].(string)
	key, _ := row["key"].(string)
	argv := make([]string, 0, 8+2*len(CardOptions()))
	argv = append(argv, binary, "post", "--producer-id", ProducerID, "--producer-kind", ProducerKind,
		"--dedup-key", "wait-escalation:"+firstEight(sid)+":"+key, "--payload", CardPayload(row, threshold))
	for _, option := range CardOptions() {
		argv = append(argv, "--option", option)
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // fixed argv, resolved client path.
	var stdout bytes.Buffer
	command.Stdout, command.Stderr = &stdout, io.Discard
	if err := command.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return ""
		}
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "ITEM_ID:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "ITEM_ID:"))
		}
	}
	return ""
}

// RenderBlock renders the `STALE WAITS` block: one line per stale wait, however
// long the list.
func RenderBlock(rows []map[string]any, threshold int) string {
	stale := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if action, _ := row["action"].(string); action == "escalate" || action == "carded" {
			stale = append(stale, row)
		}
	}
	lines := []string{fmt.Sprintf("STALE WAITS — waits whose observable has not moved for %d h", threshold/3600)}
	for _, row := range stale {
		sid, _ := row["session_id"].(string)
		waitSince, _ := row["wait_since"].(string)
		observable, _ := row["wait_observable"].(string)
		lines = append(lines, fmt.Sprintf("  [%s] · waiting since %s · %s", firstEight(sid), orDefault(waitSince, "?"), orDefault(observable, "(none)")))
		if action, _ := row["action"].(string); action == "escalate" {
			card, _ := row["card"].(string)
			lines = append(lines, "      card: "+orDefault(card, "post failed"))
		} else {
			carded, _ := row["wait_carded"].(string)
			lines = append(lines, "      card: already carded "+carded)
		}
	}
	if len(stale) == 0 {
		lines = append(lines, "  (none)")
	}
	return strings.Join(lines, "\n")
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// options are the parsed `render` flags.
type options struct {
	threshold          int
	now                string
	store              string
	round              string
	jsonOut            string
	noPost             bool
	declaredWaitScript string
	livenessScript     string
	attentionAskScript string
}

// Run is the CLI entry point: `drive-escalate render`.
func Run(argv []string, stdout, stderr io.Writer, deps Deps) int {
	deps = deps.withDefaults()
	if len(argv) == 0 {
		_, _ = io.WriteString(stderr, topHelp())
		return Refused
	}
	switch argv[0] {
	case "-h", "--help":
		_, _ = io.WriteString(stdout, topHelp())
		return 0
	case "render":
		opts, code, done := parseRenderArgs(argv[1:], stdout, stderr)
		if done {
			return code
		}
		return cmdRender(opts, stdout, stderr, deps)
	}
	if strings.HasPrefix(argv[0], "-") {
		fmt.Fprintf(stderr, "usage: drive-escalate.py [-h] {render} ...\n")
		fmt.Fprintf(stderr, "drive-escalate.py: error: unrecognized arguments: %s\n", strings.Join(argv, " "))
		return Refused
	}
	fmt.Fprintf(stderr, "usage: drive-escalate.py [-h] {render} ...\n")
	fmt.Fprintf(stderr, "drive-escalate.py: error: argument command: invalid choice: '%s' (choose from 'render')\n", argv[0])
	return Refused
}

// parseRenderArgs parses the render subcommand's flags. done is true when the
// caller should return code immediately (help or an argparse error).
func parseRenderArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	opts := options{threshold: defaultThreshold()}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "-h" || arg == "--help" {
			_, _ = io.WriteString(stdout, renderHelp())
			return opts, 0, true
		}
		name, value, hasValue := splitFlag(arg)
		if name == "--no-post" {
			if hasValue {
				return opts, renderArgError(stderr, "argument --no-post: ignored explicit argument '"+value+"'"), true
			}
			opts.noPost = true
			continue
		}
		target := opts.field(name)
		if target == nil && name != "--threshold-seconds" {
			return opts, renderArgError(stderr, "unrecognized arguments: "+arg), true
		}
		next, taken, ok := takeValue(argv, index, value, hasValue)
		if !ok {
			return opts, renderArgError(stderr, "argument "+name+": expected one argument"), true
		}
		index, value = next, taken
		if target == nil {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return opts, renderArgError(stderr, "argument --threshold-seconds: invalid int value: '"+value+"'"), true
			}
			opts.threshold = parsed
			continue
		}
		*target = value
	}
	return opts, 0, false
}

func takeValue(argv []string, index int, value string, hasValue bool) (int, string, bool) {
	if hasValue {
		return index, value, true
	}
	if index+1 >= len(argv) {
		return index, "", false
	}
	return index + 1, argv[index+1], true
}

func (o *options) field(name string) *string {
	switch name {
	case "--now":
		return &o.now
	case "--store":
		return &o.store
	case "--round":
		return &o.round
	case "--json-out":
		return &o.jsonOut
	case "--declared-wait-script":
		return &o.declaredWaitScript
	case "--liveness-script":
		return &o.livenessScript
	case "--attention-ask-script":
		return &o.attentionAskScript
	}
	return nil
}

func splitFlag(arg string) (string, string, bool) {
	if eq := strings.Index(arg, "="); strings.HasPrefix(arg, "--") && eq > 0 {
		return arg[:eq], arg[eq+1:], true
	}
	return arg, "", false
}

func renderArgError(stderr io.Writer, message string) int {
	fmt.Fprint(stderr, renderUsage())
	fmt.Fprintf(stderr, "drive-escalate.py render: error: %s\n", message)
	return Refused
}

func defaultThreshold() int {
	if raw := os.Getenv("SUPERVISOR_WAIT_ESCALATE_SECONDS"); raw != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			return parsed
		}
	}
	return DefaultThresholdSeconds
}

func storePath(override string) string {
	if override != "" {
		return override
	}
	if env := os.Getenv("SUPERVISOR_WAIT_ESCALATE_STORE"); env != "" {
		return env
	}
	return statehome.ServiceStateDir(filepath.Join("fleet-drive", "waits.json"))
}

func parseNow(value string, fallback func() float64) (float64, error) {
	if value == "" {
		return fallback(), nil
	}
	text := strings.TrimSpace(value)
	if parsed, err := strconv.ParseFloat(text, 64); err == nil {
		return parsed, nil
	}
	normalized := strings.Replace(text, "Z", "+00:00", 1)
	layouts := []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02"}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return float64(parsed.UnixNano()) / 1e9, nil
		}
	}
	return 0, errors.Errorf(context.Background(), "invalid --now value %q", value)
}

func cmdRender(opts options, stdout, stderr io.Writer, deps Deps) int {
	deps = resolveDeps(opts, deps)
	records, reason := deps.ReadWaits()
	if reason != "" {
		fmt.Fprintf(stderr, "drive-escalate: %s\n", reason)
		return Refused
	}
	path := storePath(opts.store)
	store, reason := LoadStore(path)
	if reason != "" {
		fmt.Fprintf(stderr, "drive-escalate: %s -- refusing to read it as an empty store\n", reason)
		return Refused
	}
	now, err := parseNow(opts.now, deps.Now)
	if err != nil {
		fmt.Fprintf(stderr, "drive-escalate: %s\n", err.Error())
		return 1
	}
	live, liveReason := deps.LiveSessions()
	if liveReason != "" {
		fmt.Fprintf(stderr, "drive-escalate: %s — no row carded this round\n", liveReason)
	}
	rows := buildRows(records, store, now, opts.threshold, live)
	if applyRows(rows, store, opts.threshold, opts, deps) {
		if err := SaveStore(store, path); err != nil {
			fmt.Fprintf(stderr, "drive-escalate: %s\n", err.Error())
			return 1
		}
	}
	_, _ = io.WriteString(stdout, RenderBlock(rows, opts.threshold)+"\n")
	if opts.jsonOut != "" {
		if err := writeJSONOut(opts.jsonOut, opts.round, rows); err != nil {
			fmt.Fprintf(stderr, "drive-escalate: %s\n", err.Error())
			return 1
		}
	}
	return 0
}

// resolveDeps wires the --declared-wait-script / --liveness-script seams into the
// injected deps.
func resolveDeps(opts options, deps Deps) Deps {
	if script := opts.declaredWaitScript; script != "" {
		deps.ReadWaits = func() ([]map[string]any, string) { return ReadWaitsScript(script, nil) }
	}
	if script := opts.livenessScript; script != "" {
		deps.LiveSessions = func() (map[string]bool, string) { return LiveSessionsScript(script, nil) }
	}
	return deps
}

// buildRows dispositions every declaration against the store and the live set.
func buildRows(records []map[string]any, store map[string]any, now float64, threshold int, live map[string]bool) []map[string]any {
	rows := make([]map[string]any, 0, len(records))
	for _, record := range records {
		sid, _ := record["session_id"].(string)
		rows = append(rows, Disposition(record, store, now, threshold, IsAlive(sid, live)))
	}
	return rows
}

// applyRows posts the escalating cards and updates the store's dedup state;
// returns whether anything changed.
func applyRows(rows []map[string]any, store map[string]any, threshold int, opts options, deps Deps) bool {
	changed := false
	for _, row := range rows {
		action, _ := row["action"].(string)
		if action == "unreadable" {
			continue
		}
		priorCarded, _ := row["wait_carded"].(string)
		key, _ := row["key"].(string)
		posted := ""
		if action == "escalate" {
			if opts.noPost {
				row["card"] = "not posted (--no-post)"
			} else {
				posted = deps.PostCard(row, threshold, opts.attentionAskScript)
				row["card"] = posted
			}
		}
		newCarded := ""
		if posted != "" {
			newCarded = key
		} else if priorCarded == key {
			newCarded = priorCarded
		}
		sid, _ := row["session_id"].(string)
		entry := map[string]any{"wait_since": row["wait_since"], "wait_observable": row["wait_observable"], "wait_carded": newCarded}
		if !reflect.DeepEqual(store[sid], entry) {
			store[sid] = entry
			changed = true
		}
	}
	return changed
}

func writeJSONOut(path, round string, rows []map[string]any) error {
	document := map[string]any{"round": nil, "rows": rows}
	if round != "" {
		document["round"] = round
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func renderUsage() string {
	return renderUsageText
}

func topHelp() string {
	return topHelpText
}

func renderHelp() string {
	return renderUsageText + "\n" + renderOptionsText
}

const renderUsageText = `usage: drive-escalate.py render [-h] [--threshold-seconds THRESHOLD_SECONDS]
                                [--now NOW] [--store STORE] [--round ROUND]
                                [--json-out JSON_OUT] [--no-post]
                                [--declared-wait-script DECLARED_WAIT_SCRIPT]
                                [--liveness-script LIVENESS_SCRIPT]
                                [--attention-ask-script ATTENTION_ASK_SCRIPT]
`

const renderOptionsText = `options:
  -h, --help            show this help message and exit
  --threshold-seconds THRESHOLD_SECONDS
  --now NOW             override the clock (epoch seconds or ISO-8601)
  --store STORE         wait store path (default: the live one)
  --round ROUND         round tag, for the payload
  --json-out JSON_OUT   also write the rows here
  --no-post             detect and render, post nothing
  --declared-wait-script DECLARED_WAIT_SCRIPT
  --liveness-script LIVENESS_SCRIPT
  --attention-ask-script ATTENTION_ASK_SCRIPT
`

const topHelpText = `usage: drive-escalate.py [-h] {render} ...

positional arguments:
  {render}
    render    card every wait whose observable has not moved for 24 h

options:
  -h, --help  show this help message and exit
`
