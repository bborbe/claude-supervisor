// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package openqueue gates on the flag, ranks the admitted queue, and selects the
// rows a fleet round may open. It is the Go home of `scripts/open-queue.py`.
//
// The flag decides WHETHER a row is admitted; priority then age decide only the
// order among the admitted. The capacity caps how many of the admitted rows the
// free worker slots take, and every row not opened is reported with a reason.
//
// Exit codes: 0 selected (including zero rows) · 2 a read failed, reason on stderr.
package openqueue

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// NoPriority sorts every row carrying no priority after every row that has one.
const NoPriority = 1000000

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Context context.Context
	Inputs  Inputs
}

// Inputs are the injectable readers the leg composes. A nil function field is an
// unreadable source, never a fabricated answer: the leg refuses rather than
// opening rows on an unknown guard state.
type Inputs struct {
	// Approved returns the approved-but-unstarted rows for tasksDir.
	Approved func(ctx context.Context, tasksDir string) (ApprovedPayload, error)
	// Rows reads the vault's typed vault-api rows for the collect. nil fails the
	// collect — an empty row set would open nothing on a broken read.
	Rows RowReader
	// VaultName resolves the configured vault whose root owns the tasks dir, so
	// the rows read is keyed by the vault's configured name rather than the
	// directory basename (which may differ). nil fails the collect.
	VaultName func(ctx context.Context, vaultRoot string) (string, error)
	// Capacity returns live workers and the target (nil = unlimited); ok false is
	// an unreadable capacity store, never zero free slots.
	Capacity func(ctx context.Context) (live int, target *int, ok bool)
	// Stopped reports whether the subject (goal or topic) is stood down; vault
	// is the vault root the subject's page lives in.
	Stopped func(vault, subject, branch string) bool
	// DeclaredWait returns the declared-wait verdict and mechanism for one session.
	DeclaredWait func(sid, stateDir string, now time.Time) (verdict, mechanism string, err error)
	// AttentionDir is the Stop-event log directory. "" resolves ATTENTION_STATE_DIR,
	// then ~/.claude/state/attention.
	AttentionDir string
	// Now is the clock used when --now is absent.
	Now func() time.Time
}

// ApprovedEntry is one row as `approved-not-started.py --json` reports it.
type ApprovedEntry struct {
	Name       string  `json:"name"`
	ApprovedAt string  `json:"approved_at"`
	AgeSeconds float64 `json:"age_seconds"`
	Manager    *string `json:"manager"`
}

// ApprovedPayload is the approved-but-unstarted queue.
type ApprovedPayload struct {
	Rows []ApprovedEntry `json:"rows"`
}

// Row is one admitted row, after the guards passed.
type Row struct {
	Name       string
	ApprovedAt string
	AgeSeconds float64
	Manager    *string
	Flagged    bool
	Priority   *int
}

// Skipped is one refused row and the first guard or gate that refused it.
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// selectedEntry is one opened row in the JSON envelope.
type selectedEntry struct {
	Name   string `json:"name"`
	Action string `json:"action"`
}

// jsonOutput is the `--json` envelope.
type jsonOutput struct {
	Selected []selectedEntry `json:"selected"`
	Skipped  []Skipped       `json:"skipped"`
	Live     int             `json:"live"`
	Target   *int            `json:"target"`
	Render   string          `json:"render"`
}

// options are the parsed flags.
type options struct {
	tasksDir  string
	haveTasks bool
	now       *string
	vault     string
	asJSON    bool
}

// Main runs the open-queue leg.
func Main(argv []string, deps MainDeps) int {
	stdout := deps.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := deps.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	opts, code, done := parseArgs(argv, stdout, stderr)
	if done {
		return code
	}
	if !isDir(opts.tasksDir) {
		fmt.Fprintln(stdout, "open-queue: unknown")
		fmt.Fprintf(stderr, "❌ tasks dir not found: %s\n", opts.tasksDir)
		return 2
	}
	ctx := deps.Context
	if ctx == nil {
		ctx = context.Background()
	}
	today, err := resolveToday(ctx, opts.now, deps.Inputs.now())
	if err != nil {
		fmt.Fprintln(stdout, "open-queue: unknown")
		fmt.Fprintf(stderr, "❌ bad --now: %s\n", deref(opts.now))
		return 2
	}
	rows, skipped, err := Collect(ctx, opts.tasksDir, CollectDeps{
		Today:  today,
		Vault:  opts.vault,
		Stderr: stderr,
		Inputs: deps.Inputs,
	})
	if err != nil {
		fmt.Fprintln(stdout, "open-queue: unknown")
		if errors.Is(err, ErrRowsUnreadable) {
			fmt.Fprintf(stderr, "⚠️ vault-api rows unreadable — %s\n", err)
		} else {
			fmt.Fprintf(stderr, "⚠️ approved queue unreadable — %s\n", err)
		}
		return 2
	}
	live, target, ok := deps.Inputs.capacity(ctx)
	if !ok {
		fmt.Fprintln(stdout, "open-queue: unknown")
		fmt.Fprintf(stderr, "⚠️ capacity unreadable — cannot tell free slots from a full fleet\n")
		return 2
	}
	opened, selectSkipped := Select(rows, live, target)
	allSkipped := append(append([]Skipped{}, skipped...), selectSkipped...)
	if opts.asJSON {
		return writeJSON(stdout, stderr, opened, allSkipped, live, target, opts.vault)
	}
	fmt.Fprintln(stdout, Render(opened, allSkipped, live, target))
	return 0
}

// resolveToday is the `--now` reference instant. An absent or empty value is the
// current instant, truncated to the second the CLI round-trip the Python made
// leaves.
func resolveToday(ctx context.Context, value *string, now time.Time) (time.Time, error) {
	if value == nil || *value == "" {
		return now.Truncate(time.Second), nil
	}
	parsed, err := pkg.AsNow(ctx, *value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.Truncate(time.Second), nil
}

// parseArgs mirrors the Python argparse surface.
func parseArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	var opts options
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return opts, 0, true
		case arg == "--json":
			opts.asJSON = true
		case strings.HasPrefix(arg, "--json="):
			fmt.Fprintf(stderr, "open-queue.py: error: argument --json: ignored explicit argument %q\n",
				strings.TrimPrefix(arg, "--json="))
			return opts, 2, true
		default:
			next, handled, code := parseValueFlag(argv, index, arg, &opts, stderr)
			if handled {
				if code >= 0 {
					return opts, code, true
				}
				index = next
				continue
			}
			fmt.Fprintf(stderr, "open-queue.py: error: unrecognized arguments: %s\n", arg)
			return opts, 2, true
		}
	}
	if !opts.haveTasks {
		fmt.Fprintln(stderr,
			"open-queue.py: error: the following arguments are required: --tasks-dir")
		return opts, 2, true
	}
	return opts, 0, false
}

// parseValueFlag handles the flags that take one value. It returns the index of
// the value consumed, whether the flag matched, and a non-negative exit code
// when the call should stop.
func parseValueFlag(
	argv []string, index int, arg string, opts *options, stderr io.Writer,
) (int, bool, int) {
	for _, name := range []string{"--tasks-dir", "--now", "--vault"} {
		if arg != name && !strings.HasPrefix(arg, name+"=") {
			continue
		}
		value, next, ok := flagValue(argv, index, name)
		if !ok {
			fmt.Fprintf(stderr, "open-queue.py: error: argument %s: expected one argument\n", name)
			return index, true, 2
		}
		switch name {
		case "--tasks-dir":
			opts.tasksDir, opts.haveTasks = value, true
		case "--now":
			opts.now = &value
		case "--vault":
			opts.vault = value
		}
		return next, true, -1
	}
	return index, false, -1
}

// flagValue returns the value for one flag and the index of that value.
func flagValue(argv []string, index int, name string) (string, int, bool) {
	arg := argv[index]
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), index, true
	}
	if index+1 >= len(argv) ||
		(strings.HasPrefix(argv[index+1], "-") && !looksNumeric(argv[index+1])) {
		return "", index, false
	}
	return argv[index+1], index + 1, true
}

// looksNumeric reports whether text parses as a number — argparse accepts a
// negative number as an option value.
func looksNumeric(text string) bool {
	_, err := strconv.ParseFloat(text, 64)
	return err == nil
}

// printHelp writes the argparse-style help text.
func printHelp(stdout io.Writer) {
	fmt.Fprintln(stdout,
		"usage: open-queue.py [-h] --tasks-dir TASKS_DIR [--now NOW] [--vault VAULT]\n"+
			"                     [--json]")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout,
		"Gate on the flag, rank the admitted queue, and select the rows a fleet round may open")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "options:")
	fmt.Fprintln(stdout, "  -h, --help            show this help message and exit")
	fmt.Fprintln(stdout, "  --tasks-dir TASKS_DIR")
	fmt.Fprintln(stdout, "                        the vault's task directory")
	fmt.Fprintln(stdout, "  --now NOW             ISO date or datetime for the defer guard (default: now)")
	fmt.Fprintln(stdout, "  --vault VAULT         vault name, used to compose each row's ready-to-run action")
	fmt.Fprintln(stdout, "  --json                emit the selection as JSON")
}

// Select splits the admitted rows into (opened, skipped).
//
// The flag is the gate, applied first: an unflagged row is never admitted and is
// reported as `not flagged`. A nil target (unlimited) admits nothing — a removed
// cap is not a licence to open the whole queue.
func Select(rows []Row, live int, target *int) ([]Row, []Skipped) {
	flagged := make([]Row, 0, len(rows))
	unflagged := make([]Skipped, 0, len(rows))
	for _, row := range rows {
		if row.Flagged {
			flagged = append(flagged, row)
			continue
		}
		unflagged = append(unflagged, Skipped{Name: row.Name, Reason: "not flagged"})
	}
	if target == nil {
		skipped := capacitySkipped(flagged)
		return []Row{}, append(skipped, unflagged...)
	}
	free := *target - live
	if free < 0 {
		free = 0
	}
	if free > len(flagged) {
		free = len(flagged)
	}
	opened := flagged[:free]
	skipped := capacitySkipped(flagged[free:])
	return opened, append(skipped, unflagged...)
}

// capacitySkipped marks every row as skipped for capacity.
func capacitySkipped(rows []Row) []Skipped {
	out := make([]Skipped, 0, len(rows))
	for _, row := range rows {
		out = append(out, Skipped{Name: row.Name, Reason: "capacity"})
	}
	return out
}

// Render is the round's block. Zero free slots and an unlimited target each have
// their own line, so a full fleet, a removed target and an empty queue never
// render the same.
func Render(opened []Row, skipped []Skipped, live int, target *int) string {
	if target == nil {
		return "open-queue: target unlimited — selected 0 (workers unlimited)"
	}
	if maxInt(0, *target-live) == 0 {
		return fmt.Sprintf("open-queue: no free slots — selected 0 (workers %d/%d)", live, *target)
	}
	lines := make([]string, 0, 1+len(opened)+1)
	lines = append(lines,
		fmt.Sprintf("open-queue: selected %d (workers %d/%d)", len(opened), live, *target))
	for index, row := range opened {
		why := "flagged · no priority"
		if row.Priority != nil {
			why = fmt.Sprintf("flagged · priority %d", *row.Priority)
		}
		lines = append(lines, fmt.Sprintf("  %d. %s — %s", index+1, row.Name, why))
	}
	if len(skipped) > 0 {
		lines = append(lines, fmt.Sprintf("  skipped: %d — %s", len(skipped), skipDetail(skipped)))
	}
	return strings.Join(lines, "\n")
}

// skipDetail is the `N reason` tally, sorted by reason.
func skipDetail(skipped []Skipped) string {
	counts := map[string]int{}
	for _, row := range skipped {
		counts[row.Reason]++
	}
	reasons := make([]string, 0, len(counts))
	for reason := range counts {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	parts := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		parts = append(parts, fmt.Sprintf("%d %s", counts[reason], reason))
	}
	return strings.Join(parts, " · ")
}

// maxInt returns the larger of two ints.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// writeJSON emits the selection as Python's `json.dump(..., indent=2)` does.
func writeJSON(
	stdout, stderr io.Writer, opened []Row, skipped []Skipped,
	live int, target *int, vault string,
) int {
	vaultSuffix := ""
	if vault != "" {
		vaultSuffix = " --vault " + ShlexQuote(vault)
	}
	selected := make([]selectedEntry, 0, len(opened))
	for _, row := range opened {
		selected = append(selected, selectedEntry{
			Name:   row.Name,
			Action: "/supervisor:open " + ShlexQuote(row.Name) + " --task" + vaultSuffix,
		})
	}
	payload := jsonOutput{
		Selected: selected,
		Skipped:  skipped,
		Live:     live,
		Target:   target,
		Render:   Render(opened, skipped, live, target),
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "open-queue: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(escapeNonASCII(buffer.Bytes())); err != nil {
		fmt.Fprintf(stderr, "open-queue: %v\n", err)
		return 1
	}
	return 0
}

// escapeNonASCII rewrites every rune outside printable ASCII as Python's
// `ensure_ascii=True` does.
func escapeNonASCII(in []byte) []byte {
	var out strings.Builder
	out.Grow(len(in))
	for _, r := range string(in) {
		if r < 0x7F {
			out.WriteRune(r)
			continue
		}
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&out, `\u%04x`, r)
	}
	return []byte(out.String())
}

// shlexSafe is Python's shlex.quote safe-character class.
var shlexSafe = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)

// ShlexQuote quotes one argument the way Python's `shlex.quote` does.
func ShlexQuote(text string) string {
	if text == "" {
		return "''"
	}
	if shlexSafe.MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// deref returns the pointed-to string, or "" for nil.
func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// capacity returns the injected capacity, or ok=false when no reader is wired.
func (in Inputs) capacity(ctx context.Context) (int, *int, bool) {
	if in.Capacity == nil {
		return 0, nil, false
	}
	return in.Capacity(ctx)
}

// vaultName resolves the configured vault owning vaultRoot, or an error when no
// resolver is wired.
func (in Inputs) vaultName(ctx context.Context, vaultRoot string) (string, error) {
	if in.VaultName == nil {
		return "", errors.Errorf(ctx, "vault name resolver not configured")
	}
	return in.VaultName(ctx, vaultRoot)
}

// approved returns the injected approved queue, or an error when none is wired.
func (in Inputs) approved(ctx context.Context, tasksDir string) (ApprovedPayload, error) {
	if in.Approved == nil {
		return ApprovedPayload{}, errors.Errorf(ctx, "approved reader not configured")
	}
	return in.Approved(ctx, tasksDir)
}

// stopped returns whether the subject is stood down; a nil reader answers false.
func (in Inputs) stopped(vault, subject, branch string) bool {
	if in.Stopped == nil {
		return false
	}
	return in.Stopped(vault, subject, branch)
}

// declaredWait returns the declared-wait verdict; a nil reader answers no wait.
func (in Inputs) declaredWait(sid, stateDir string, now time.Time) (string, string, error) {
	if in.DeclaredWait == nil {
		return "", "", nil
	}
	return in.DeclaredWait(sid, stateDir, now)
}

// attentionDir resolves the Stop-event log directory.
func (in Inputs) attentionDir() string {
	if in.AttentionDir != "" {
		return in.AttentionDir
	}
	if env := os.Getenv("ATTENTION_STATE_DIR"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "~/.claude/state/attention"
	}
	return filepath.Join(home, ".claude", "state", "attention")
}

// now resolves the clock used when --now is absent.
func (in Inputs) now() time.Time {
	if in.Now != nil {
		return in.Now()
	}
	return time.Now()
}
