// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetsweepbudget bounds the fleet sweep leg by its share of the round's limit.
//
// The Go port of the former fleet-sweep-budget script: same arguments, same
// stdout/stderr bytes and same exit codes (0 CONTINUE, 2 REFUSED, 3 TERMINAL), pinned
// by the parity fixture in `testdata/fleetsweepbudget/fixtures.json`.
package fleetsweepbudget

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// DefaultSweepSharePercent is the sweep's share of the round's limit, as a percentage.
//
// The single home for the value: `docs/fleet-sweep-budget.md` names this constant and
// states no number, and `pkg/check/fleet_sweep_budget.go` fails if the number appears
// in the prose. Sized from the measurements the former module docstring recorded: a
// 784 s sweep against a 1080 s round left nothing for the drive leg, while the rounds
// that completed both legs did so in roughly half the bound -- so the sweep is allowed
// just over half, and the remainder is the drive leg's.
const DefaultSweepSharePercent = 60

// The three-state exit contract: CONTINUE runs the next pass, TERMINAL stops the
// sweep, REFUSED is a failed read and is never a verdict about the share.
const (
	// ExitContinue means the sweep is inside its share and may run the next pass.
	ExitContinue = 0
	// ExitRefused means the arguments or the round's receipt are unusable.
	ExitRefused = 2
	// ExitTerminal means the sweep's share is exhausted and the sweep must stop.
	ExitTerminal = 3
)

const (
	// livenessBranches are the session-tier prefixes a liveness file may carry.
	livenessBranches = "goal,topic,fleet,task"
	// defaultSlackSeconds is the receipt window's slack when liveness reports none.
	defaultSlackSeconds = 180
	// defaultCadenceSeconds is the declared interval when no cadence file exists.
	defaultCadenceSeconds = 900
	// livenessTimeout bounds one `manager-liveness --json` read.
	livenessTimeout = 20 * time.Second
	// refusedHint is the second stderr line on an argument/receipt refusal.
	refusedHint = "  a refused read is not a measurement: take neither the CONTINUE " +
		"nor the TERMINAL branch on it"
)

// options is the parsed CLI surface.
type options struct {
	subject      string
	branch       string
	startedAt    string
	sharePercent int
	completed    string
	total        string
	remaining    []string
	now          string
}

// stringList is the repeatable `--remaining NAME` flag.
type stringList []string

// String renders the collected names for the flag package's error output.
func (s *stringList) String() string { return strings.Join(*s, ",") }

// Set appends one `--remaining` occurrence.
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// refusedError is an argument or receipt refusal: a failed read, never a verdict.
type refusedError struct{ message string }

// Error returns the refusal's message.
func (e *refusedError) Error() string { return e.message }

// refused builds a refusedError.
func refused(format string, args ...any) error {
	return &refusedError{message: fmt.Sprintf(format, args...)}
}

// Run is `claude-wrapper fleet-sweep-budget` — the former script's CLI.
//
// Usage:
//
//	fleet-sweep-budget --subject "Fleet Manager" --branch fleet
//	                   --started-at <ISO8601> [--share-percent N]
//	                   [--completed N] [--total M] [--remaining NAME ...]
//	                   [--now <ISO8601>]
//
// Output is one line, and the leading token is the contract: CONTINUE (exit 0),
// TERMINAL: (exit 3) or a REFUSED message on stderr (exit 2).
func Run(argv []string, stdout, stderr io.Writer) int {
	opts, err := parseOptions(argv, stderr)
	if err != nil {
		return ExitRefused
	}
	started, err := parseStamp(opts.startedAt, "started-at")
	if err != nil {
		return writeRefused(stderr, err)
	}
	now, err := parseNow(opts.now)
	if err != nil {
		return writeRefused(stderr, err)
	}
	completed, err := nonNegative(opts.completed, "completed")
	if err != nil {
		return writeRefused(stderr, err)
	}
	total, err := nonNegative(opts.total, "total")
	if err != nil {
		return writeRefused(stderr, err)
	}
	if opts.sharePercent <= 0 || opts.sharePercent >= 100 {
		return writeRefused(stderr, refused(
			"--share-percent must be between 1 and 99: %d", opts.sharePercent))
	}
	limit, basis, err := roundLimit(opts.subject, opts.branch)
	if err != nil {
		return writeRefused(stderr, err)
	}
	elapsed := now.Sub(started).Seconds()
	if elapsed < 0 {
		fmt.Fprintf(stderr,
			"fleet-sweep-budget: REFUSED -- --started-at is %ds in the future (clock skew, "+
				"or the wrong stamp); an unreadable elapsed time is not a share verdict\n",
			int(-elapsed))
		return ExitRefused
	}
	share := limit * float64(opts.sharePercent) / 100.0
	// Validated on EVERY branch, never only on TERMINAL: a mismatched remainder is a
	// refused read whatever the clock says.
	if message := refuseRemainder(total, completed, opts.remaining); message != "" {
		fmt.Fprintln(stderr, message)
		return ExitRefused
	}
	if elapsed >= share {
		fmt.Fprintln(stdout, renderTerminal(elapsed, share, completed, total, opts.remaining))
		return ExitTerminal
	}
	fmt.Fprintf(stdout,
		"CONTINUE elapsed=%ds remaining=%ds share=%ds completed=%s (round limit %ds, %s)\n",
		int(elapsed), int(share-elapsed), int(share), progress(completed, total),
		int(limit), basis)
	return ExitContinue
}

// parseOptions parses the CLI flags. A malformed call is a usage error (exit 2),
// matching argparse's exit code.
func parseOptions(argv []string, stderr io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("fleet-sweep-budget", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.subject, "subject", "",
		`the round subject (the fleet tier uses "Fleet Manager")`)
	flags.StringVar(&opts.branch, "branch", "fleet",
		"the session tier; `fleet` selects the fleet round's receipt")
	flags.StringVar(&opts.startedAt, "started-at", "",
		"the sweep leg's own start, ISO8601")
	flags.IntVar(&opts.sharePercent, "share-percent", DefaultSweepSharePercent,
		"the sweep's share of the round's limit, in percent")
	flags.StringVar(&opts.completed, "completed", "0", "sections already read this sweep")
	flags.StringVar(&opts.total, "total", "0", "sections in this sweep's set")
	flags.Var((*stringList)(&opts.remaining), "remaining",
		"a section left unread; repeat once per section so TERMINAL can name them")
	flags.StringVar(&opts.now, "now", "",
		"the current time, ISO8601 (defaults to the real clock; a test seam)")
	if err := flags.Parse(argv); err != nil {
		return options{}, err
	}
	if opts.subject == "" {
		fmt.Fprintln(stderr, "fleet-sweep-budget: error: the following arguments are required: --subject")
		return options{}, errors.New(context.Background(), "missing --subject")
	}
	if opts.startedAt == "" {
		fmt.Fprintln(stderr, "fleet-sweep-budget: error: the following arguments are required: --started-at")
		return options{}, errors.New(context.Background(), "missing --started-at")
	}
	return opts, nil
}

// parseNow reads the `--now` seam, or the real clock when it is absent.
func parseNow(text string) (time.Time, error) {
	if text == "" {
		return time.Now(), nil
	}
	return parseStamp(text, "now")
}

// parseStamp parses an ISO8601 stamp as an aware time. A naive stamp is read as
// local time, as the Python `astimezone()` call did.
func parseStamp(text, flagName string) (time.Time, error) {
	raw := strings.TrimSpace(text)
	if strings.HasSuffix(raw, "Z") || strings.HasSuffix(raw, "z") {
		raw = raw[:len(raw)-1] + "+00:00"
	}
	zoned := []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04Z07:00",
	}
	for _, layout := range zoned {
		if stamp, err := time.Parse(layout, raw); err == nil {
			return stamp, nil
		}
	}
	naive := []string{
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range naive {
		if stamp, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return stamp, nil
		}
	}
	return time.Time{}, refused("--%s is not an ISO8601 timestamp: %s", flagName, pyRepr(text))
}

// nonNegative parses a count as a non-negative int; a bad one refuses rather than
// defaulting.
func nonNegative(text, flagName string) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, refused("--%s is not an integer: %s", flagName, pyRepr(text))
	}
	if value < 0 {
		return 0, refused("--%s is negative: %d", flagName, value)
	}
	return value, nil
}

// pyRepr renders a string the way Python's `%r` does for the messages that embed a
// caller value: single-quoted unless the value carries a single quote and no double.
func pyRepr(value string) string {
	quote := "'"
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		quote = `"`
	}
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, quote, `\`+quote)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	escaped = strings.ReplaceAll(escaped, "\t", `\t`)
	return quote + escaped + quote
}

// writeRefused prints the REFUSED line and the hint (the refusal is an argument or
// receipt failure) and returns the REFUSED exit code.
func writeRefused(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "fleet-sweep-budget: REFUSED -- %s\n", err.Error())
	fmt.Fprintln(stderr, refusedHint)
	return ExitRefused
}

// progress renders `<n>/<total>`, or `<n>/?` when the caller did not pass a total.
func progress(completed, total int) string {
	if total == 0 {
		return fmt.Sprintf("%d/?", completed)
	}
	return fmt.Sprintf("%d/%d", completed, total)
}

// renderTerminal is the TERMINAL line: one line, leading token fixed, nothing after it.
func renderTerminal(elapsed, share float64, completed, total int, remaining []string) string {
	left := len(remaining)
	if total > 0 {
		left = max(total-completed, 0)
	}
	named := "none named"
	if len(remaining) > 0 {
		named = strings.Join(remaining, ", ")
	}
	overshoot := max(int(elapsed)-int(share), 0)
	return fmt.Sprintf(
		"TERMINAL: fleet sweep share exhausted -- elapsed %ds >= share %ds; overshoot=%ds; "+
			"completed %s sections, %d left unread: %s -- reported as a failure, never a hold",
		int(elapsed), int(share), overshoot, progress(completed, total), left, named)
}

// refuseRemainder returns the stderr line when the named remainder does not match
// `total - completed`, or "" when the report is consistent.
func refuseRemainder(total, completed int, remaining []string) string {
	left := max(total-completed, 0)
	if total > 0 && len(remaining) != left {
		return fmt.Sprintf(
			"fleet-sweep-budget: REFUSED -- %d section(s) left unread but %d `--remaining` "+
				"name(s) given; pass exactly one per unread section, and none when none are "+
				"left (a name count that does not match the remainder hides sections while "+
				"the count stays correct)", left, len(remaining))
	}
	return ""
}

// roundLimit is the round's own limit in seconds, from the receipt's `window()`.
// Every failure is REFUSED, never exit 1.
func roundLimit(subject, branch string) (float64, string, error) {
	slugValue, err := slug(subject, branch)
	if err != nil {
		return 0, "", refused("cannot resolve the round's limit (ValueError: %s)", err.Error())
	}
	started, limit, basis := window(slugValue)
	if started == nil || limit == 0 {
		return 0, "", refused(
			"no open round for %s (%s) -- the sweep's share has no round to take a share "+
				"of; run --start first", slugValue, basis)
	}
	return limit, basis, nil
}

// slug builds the receipt slug `<branch>--<base>` (or `<base>` for an empty branch).
func slug(subject, branch string) (string, error) {
	if branch != "" && branch != "fleet" {
		return "", errors.New(context.Background(),
			fmt.Sprintf("branch must be one of ('', 'fleet'), got %s", pyRepr(branch)))
	}
	base := slugBase(subject)
	if branch != "" {
		return branch + "--" + base, nil
	}
	return base, nil
}

// slugBase lowercases the subject and collapses every non-alphanumeric run to `-`.
func slugBase(subject string) string {
	re := regexp.MustCompile(`[^a-z0-9]+`)
	return strings.Trim(re.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// window reads the round in progress from the receipt, falling back to the cadence
// file when liveness reports no observed period.
func window(slugValue string) (started any, limit float64, basis string) {
	started = receiptStarted(slugValue)
	if started == nil {
		return nil, 0, "no receipt"
	}
	live := livenessSlug(slugValue)
	view := livenessJSON(live)
	slack := numberOr(view, "slack", defaultSlackSeconds)
	period := 0.0
	if truthy(view["period_ok"]) {
		period = numberOr(view, "period", 0)
	}
	if period != 0 {
		return started, period + slack,
			fmt.Sprintf("period=%ds(observed,1x+%s)", int(period), numberText(slack))
	}
	interval := cadenceSeconds(live)
	return started, float64(interval) + slack,
		fmt.Sprintf("period=%ds(reported,1x+%s)", interval, numberText(slack))
}

// receiptStarted returns the receipt's `round_started_at` value, or nil when the
// receipt is absent, unreadable, or carries no open round.
func receiptStarted(slugValue string) any {
	var doc map[string]any
	for _, dir := range receiptDirs() {
		raw, err := os.ReadFile(filepath.Join(dir, slugValue+".json"))
		if err != nil {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		var candidate map[string]any
		if decoder.Decode(&candidate) == nil {
			doc = candidate
			break
		}
	}
	if doc == nil {
		return nil
	}
	started, ok := doc["round_started_at"]
	if !ok || !truthy(started) {
		return nil
	}
	return started
}

// truthy mirrors Python truthiness for JSON-decoded values.
func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case string:
		return v != ""
	default:
		return true
	}
}

// numberOr reads a JSON number field, returning fallback when it is absent or not a
// number.
func numberOr(view map[string]any, key string, fallback float64) float64 {
	raw, ok := view[key]
	if !ok {
		return fallback
	}
	switch v := raw.(type) {
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return fallback
		}
		return f
	case string:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fallback
		}
		return f
	default:
		return fallback
	}
}

// numberText renders a number the way Python's `%s` does: an integer stays bare.
func numberText(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// cadenceSeconds reads the declared cadence interval, defaulting to 900 seconds.
func cadenceSeconds(live string) int {
	raw, err := os.ReadFile(livenessResolve(live, "cadence"))
	if err != nil {
		return defaultCadenceSeconds
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return defaultCadenceSeconds
	}
	return value
}

// livenessSlug resolves the liveness slug for a receipt slug: a name already carrying
// a tier prefix is used as-is; otherwise the tier whose cadence/arms file exists wins.
func livenessSlug(s string) string {
	for _, branch := range livenessBranchList() {
		if strings.HasPrefix(s, branch+"--") {
			return s
		}
	}
	for _, branch := range livenessBranchList() {
		name := branch + "--" + s
		if livenessExists(name, "cadence") || livenessExists(name, "arms") {
			return name
		}
	}
	return s
}

// livenessExists reports whether the moved liveness file or its pre-move legacy
// counterpart exists.
func livenessExists(name, ext string) bool {
	if fileExists(livenessPath(name, ext)) {
		return true
	}
	if legacy := legacyLivenessStateDir(); legacy != "" {
		return fileExists(filepath.Join(legacy, name+"."+ext))
	}
	return false
}

// livenessBranchList is the session-tier prefix set, in resolution order.
func livenessBranchList() []string {
	return strings.Split(livenessBranches, ",")
}

// livenessResolve prefers the prefixed liveness path, falling back to the legacy
// base-name path when the prefixed one does not exist.
func livenessResolve(name, ext string) string {
	prefixed := livenessPath(name, ext)
	if fileExists(prefixed) {
		return prefixed
	}
	base := ""
	if idx := strings.Index(name, "--"); idx >= 0 {
		base = name[idx+2:]
		if legacy := livenessPath(base, ext); fileExists(legacy) {
			return legacy
		}
	}
	if legacyDir := legacyLivenessStateDir(); legacyDir != "" {
		legacyPrefixed := filepath.Join(legacyDir, name+"."+ext)
		if fileExists(legacyPrefixed) {
			return legacyPrefixed
		}
		if base != "" {
			legacyBase := filepath.Join(legacyDir, base+"."+ext)
			if fileExists(legacyBase) {
				return legacyBase
			}
		}
	}
	return prefixed
}

// livenessPath is `<liveness state dir>/<name>.<ext>`.
func livenessPath(name, ext string) string {
	return filepath.Join(livenessStateDir(), name+"."+ext)
}

// fileExists reports whether path exists.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// livenessJSON runs `claude-wrapper manager-liveness --json --slug <slug>` and
// decodes the view, or returns an empty map when the read failed.
func livenessJSON(slugValue string) map[string]any {
	binary := os.Getenv("CLAUDE_WRAPPER_BIN")
	if binary == "" {
		binary = expandHome("/opt/homebrew/bin/claude-wrapper")
	}
	ctx, cancel := context.WithTimeout(context.Background(), livenessTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "manager-liveness", "--json", "--slug", slugValue)
	out, err := cmd.Output()
	if err != nil {
		return map[string]any{}
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return map[string]any{}
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	var view map[string]any
	if decoder.Decode(&view) != nil {
		return map[string]any{}
	}
	return view
}

// stateDir is the manager-receipt state directory: MANAGER_RECEIPT_STATE_DIR, else
// this service's own state root.
func stateDir() string {
	if override := os.Getenv("MANAGER_RECEIPT_STATE_DIR"); override != "" {
		return expandHome(override)
	}
	return statehome.ServiceStateDir("manager-receipts")
}

// legacyStateDir is the pre-move manager-receipt directory, read only when no
// explicit override is set.
func legacyStateDir() string {
	if os.Getenv("MANAGER_RECEIPT_STATE_DIR") != "" {
		return ""
	}
	return expandHome("~/.claude/state/manager-receipts")
}

// receiptDirs is the receipt lookup order: moved store first, then legacy.
func receiptDirs() []string {
	dirs := []string{stateDir()}
	if legacy := legacyStateDir(); legacy != "" {
		dirs = append(dirs, legacy)
	}
	return dirs
}

// livenessStateDir is the sweep-gate liveness state directory: MANAGER_LIVENESS_STATE_DIR,
// else this service's own state root.
func livenessStateDir() string {
	if override := os.Getenv("MANAGER_LIVENESS_STATE_DIR"); override != "" {
		return expandHome(override)
	}
	return statehome.ServiceStateDir("sweep-gate")
}

// legacyLivenessStateDir is the pre-move sweep-gate directory, read only when no
// explicit override is set.
func legacyLivenessStateDir() string {
	if os.Getenv("MANAGER_LIVENESS_STATE_DIR") != "" {
		return ""
	}
	return expandHome("~/.claude/state/sweep-gate")
}

// envOr returns the environment value for key, or fallback when unset or empty.
func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// expandHome expands a leading `~/` (or a bare `~`) to the home directory.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
