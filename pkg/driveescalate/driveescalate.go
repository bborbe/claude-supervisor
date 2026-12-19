// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveescalate is the Go port of `scripts/drive-escalate.py` — card a
// wait that has not moved for 24 h (the lifecycle's criterion challenge).
//
// It reads the declared waits (`claude-wrapper declared-wait --detail-json`),
// compares each declaration against its own wait store (one card per stall,
// keyed on the observable pair), and renders the `STALE WAITS` block. It never
// closes, resumes or judges a session.
//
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
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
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
	// ReadWaits returns the declared-wait records and a refusal reason, or nil and "".
	ReadWaits func() ([]map[string]any, string)
	// LiveSessions returns the live session id set and a refusal reason.
	LiveSessions func() (map[string]bool, string)
	// PostCard posts one attention card and returns its item id, or "" on failure.
	PostCard func(row map[string]any, threshold int) string
	// Now is the clock, in epoch seconds; nil uses time.Now.
	Now func() float64
}

func (d Deps) withDefaults() Deps {
	if d.ReadWaits == nil {
		d.ReadWaits = func() ([]map[string]any, string) { return ReadWaits(defaultRunner) }
	}
	if d.LiveSessions == nil {
		d.LiveSessions = func() (map[string]bool, string) { return LiveSessions(defaultRunner) }
	}
	if d.PostCard == nil {
		d.PostCard = func(row map[string]any, threshold int) string {
			return PostCard(row, threshold, "")
		}
	}
	if d.Now == nil {
		d.Now = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	}
	return d
}

// runnerResult is one subprocess outcome.
type runnerResult struct {
	Stdout string
	Stderr string
	Exit   int
	Err    error
}

func defaultRunner(argv []string, timeout time.Duration) runnerResult {
	binary := os.Getenv("CLAUDE_WRAPPER_BIN")
	if binary == "" {
		binary = defaultWrapperPath
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, binary, argv...) //nolint:gosec // fixed argv, configured wrapper path.
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	exit := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exit = exitErr.ExitCode()
			err = nil
		}
	}
	return runnerResult{Stdout: stdout.String(), Stderr: stderr.String(), Exit: exit, Err: err}
}

// ReadWaits reads the declared-wait detail records, returning a refusal reason
// instead of an error. An unreadable reader is never read as "no waits".
func ReadWaits(runner func(argv []string, timeout time.Duration) runnerResult) ([]map[string]any, string) {
	if runner == nil {
		runner = defaultRunner
	}
	result := runner([]string{"declared-wait", "--detail-json"}, probeTimeout*2)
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
// `.0` suffix.
func pyFloatRepr(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return strconv.FormatFloat(value, 'g', -1, 64)
	}
	if value == math.Trunc(value) {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// LiveSessions reads the live session ids with one `liveness-oracle --list`
// call. A failed list returns nil, never an empty set.
func LiveSessions(runner func(argv []string, timeout time.Duration) runnerResult) (map[string]bool, string) {
	if runner == nil {
		runner = defaultRunner
	}
	result := runner([]string{"liveness-oracle", "--list"}, probeTimeout*4)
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
	prior := map[string]any{}
	if existing, ok := store[sid].(map[string]any); ok {
		prior = existing
	}
	waitCarded, _ := prior["wait_carded"].(string)
	waitObservable, _ := record["ends"].(string)
	row := map[string]any{
		"session_id":      sid,
		"wait_observable": waitObservable,
		"wait_carded":     waitCarded,
		"key":             key,
		"action":          "unreadable",
		"wait_since":      "",
		"age_seconds":     nil,
		"card":            "",
	}
	ts, present := record["ts"]
	if !present || ts == nil {
		return row
	}
	stamp, ok := ts.(float64)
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
	return []string{
		"keep waiting — the observable is still live",
		"re-scope — this wait is not going to resolve",
	}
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
	binary := askScript
	if binary == "" {
		binary = attentionAskBin()
	}
	sid, _ := row["session_id"].(string)
	key, _ := row["key"].(string)
	argv := make([]string, 0, 8+2*len(CardOptions()))
	argv = append(argv,
		binary,
		"post",
		"--producer-id", ProducerID,
		"--producer-kind", ProducerKind,
		"--dedup-key", "wait-escalation:"+firstEight(sid)+":"+key,
		"--payload", CardPayload(row, threshold),
	)
	for _, option := range CardOptions() {
		argv = append(argv, "--option", option)
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // fixed argv, resolved client path.
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = io.Discard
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
		action, _ := row["action"].(string)
		if action == "escalate" || action == "carded" {
			stale = append(stale, row)
		}
	}
	lines := []string{
		fmt.Sprintf("STALE WAITS — waits whose observable has not moved for %d h", threshold/3600),
	}
	for _, row := range stale {
		sid, _ := row["session_id"].(string)
		waitSince, _ := row["wait_since"].(string)
		if waitSince == "" {
			waitSince = "?"
		}
		observable, _ := row["wait_observable"].(string)
		if observable == "" {
			observable = "(none)"
		}
		lines = append(lines, fmt.Sprintf("  [%s] · waiting since %s · %s",
			firstEight(sid), waitSince, observable))
		action, _ := row["action"].(string)
		if action == "escalate" {
			card, _ := row["card"].(string)
			if card == "" {
				card = "post failed"
			}
			lines = append(lines, "      card: "+card)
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
			opts.noPost = true
			continue
		}
		if !isRenderValueFlag(name) {
			return renderArgError(stderr, "unrecognized arguments: "+arg)
		}
		if !hasValue {
			if index+1 >= len(argv) {
				return renderArgError(stderr, "argument "+name+": expected one argument")
			}
			index++
			value = argv[index]
		}
		if name == "--threshold-seconds" {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return renderArgError(stderr,
					fmt.Sprintf("argument --threshold-seconds: invalid int value: '%s'", value))
			}
			opts.threshold = parsed
			continue
		}
		applyRenderValue(&opts, name, value)
	}
	return opts, 0, false
}

func splitFlag(arg string) (string, string, bool) {
	if strings.HasPrefix(arg, "--") {
		if eq := strings.Index(arg, "="); eq > 0 {
			return arg[:eq], arg[eq+1:], true
		}
	}
	return arg, "", false
}

func isRenderValueFlag(name string) bool {
	switch name {
	case "--threshold-seconds", "--now", "--store", "--round", "--json-out",
		"--declared-wait-script", "--liveness-script", "--attention-ask-script":
		return true
	}
	return false
}

func applyRenderValue(opts *options, name, value string) {
	switch name {
	case "--now":
		opts.now = value
	case "--store":
		opts.store = value
	case "--round":
		opts.round = value
	case "--json-out":
		opts.jsonOut = value
	case "--declared-wait-script":
		opts.declaredWaitScript = value
	case "--liveness-script":
		opts.livenessScript = value
	case "--attention-ask-script":
		opts.attentionAskScript = value
	}
}

func renderArgError(stderr io.Writer, message string) (options, int, bool) {
	fmt.Fprint(stderr, renderUsage())
	fmt.Fprintf(stderr, "drive-escalate.py render: error: %s\n", message)
	return options{}, Refused, true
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
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "state", "fleet-drive", "waits.json")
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
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02",
	} {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return float64(parsed.UnixNano()) / 1e9, nil
		}
	}
	return 0, errors.Errorf(context.Background(), "invalid --now value %q", value)
}

func cmdRender(opts options, stdout, stderr io.Writer, deps Deps) int {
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

// buildRows dispositions every declaration against the store and the live set.
func buildRows(
	records []map[string]any,
	store map[string]any,
	now float64,
	threshold int,
	live map[string]bool,
) []map[string]any {
	rows := make([]map[string]any, 0, len(records))
	for _, record := range records {
		sid, _ := record["session_id"].(string)
		rows = append(rows, Disposition(record, store, now, threshold, IsAlive(sid, live)))
	}
	return rows
}

// applyRows posts the escalating cards and updates the store's dedup state;
// returns whether anything changed.
func applyRows(
	rows []map[string]any,
	store map[string]any,
	threshold int,
	opts options,
	deps Deps,
) bool {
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
				posted = deps.PostCard(row, threshold)
				row["card"] = posted
			}
		}
		newCarded := ""
		switch {
		case posted != "":
			newCarded = key
		case priorCarded == key:
			newCarded = priorCarded
		}
		sid, _ := row["session_id"].(string)
		entry := map[string]any{
			"wait_since":      row["wait_since"],
			"wait_observable": row["wait_observable"],
			"wait_carded":     newCarded,
		}
		if !mapsEqual(store[sid], entry) {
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

func mapsEqual(left, right any) bool {
	a, err := json.Marshal(left)
	if err != nil {
		return false
	}
	b, err := json.Marshal(right)
	if err != nil {
		return false
	}
	return bytes.Equal(a, b)
}

func renderUsage() string {
	return "usage: drive-escalate.py render [-h] [--threshold-seconds THRESHOLD_SECONDS]\n" +
		"                                [--now NOW] [--store STORE] [--round ROUND]\n" +
		"                                [--json-out JSON_OUT] [--no-post]\n" +
		"                                [--declared-wait-script DECLARED_WAIT_SCRIPT]\n" +
		"                                [--liveness-script LIVENESS_SCRIPT]\n" +
		"                                [--attention-ask-script ATTENTION_ASK_SCRIPT]\n"
}

func topHelp() string {
	return "usage: drive-escalate.py [-h] {render} ...\n" +
		"\n" +
		"positional arguments:\n" +
		"  {render}\n" +
		"    render    card every wait whose observable has not moved for 24 h\n" +
		"\n" +
		"options:\n" +
		"  -h, --help  show this help message and exit\n"
}

func renderHelp() string {
	return renderUsage() +
		"\n" +
		"options:\n" +
		"  -h, --help            show this help message and exit\n" +
		"  --threshold-seconds THRESHOLD_SECONDS\n" +
		"  --now NOW             override the clock (epoch seconds or ISO-8601)\n" +
		"  --store STORE         wait store path (default: the live one)\n" +
		"  --round ROUND         round tag, for the payload\n" +
		"  --json-out JSON_OUT   also write the rows here\n" +
		"  --no-post             detect and render, post nothing\n" +
		"  --declared-wait-script DECLARED_WAIT_SCRIPT\n" +
		"  --liveness-script LIVENESS_SCRIPT\n" +
		"  --attention-ask-script ATTENTION_ASK_SCRIPT\n"
}
