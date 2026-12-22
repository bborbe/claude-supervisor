// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package stalledtabs reports a stalled TAB worker's refusal and hands the
// restart to the operator through ONE card — ported from
// `scripts/stalled-tab-restart.py` with identical arguments, stdout and exit
// codes.
//
// The fleet sweep already classifies a tab worker `stalled`. `restart-worker.py`
// is the act, but it refuses `busy-target` — and a stalled session is
// `busy`/`shell` BY DEFINITION, so the default invocation can never restart one.
// The only lift is `--allow-busy-lapse`, and the operator ruled on 2026-11-12 that
// an unattended round may not pass it: separating a lapse from a slow round is
// their judgement, and a wrong call kills in-flight work.
//
// So this leg does two things and never a third:
//
//  1. REPORTS the refusal — it runs the in-process `restart-worker` dry-run guard
//     (`dryRunRefusal`) and prints the token it returned. `--dry-run` is load-bearing
//     rather than cautious: without `--allow-busy-lapse` the leg still acts on a
//     row that flipped to `idle` between the sweep and the call, so a live
//     invocation would reintroduce the unattended restart the ruling forbids,
//     through a timing window.
//  2. HANDS THE RESTART OVER — when the refusal is `busy-target`, it posts ONE
//     card (dedup `stuck-tab:<slug>:<generation>`) and, on the operator's
//     `ANSWERED: restart it`, runs the real restart exactly once. Nothing else
//     reaches `--restart-allow-busy`; there is no timer and no autonomous branch
//     that does.
//
// Verdicts (first line of stdout), one token:
//
//	restart      the operator answered this session's card; the restart ran and was reported
//	carded       the card was posted or is already open and unanswered
//	capped       this task has been restarted twice with no progress; one escalation
//	             card was posted and no third restart will run
//	held         the session carries an operator hold; no act, and no card
//	skipped      the refusal token was something other than `busy-target`; the token
//	             is on the second line
//	cannot-tell  a probe could not decide; report it and never act
package stalledtabs

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"golang.org/x/sys/unix"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskbin"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// The six verdicts, spelled exactly as the Python's are.
const (
	// VerdictRestart — the operator answered; the restart ran and was reported.
	VerdictRestart = "restart"
	// VerdictCarded — the card was posted or is already open and unanswered.
	VerdictCarded = "carded"
	// VerdictCapped — the restart cap is spent and one escalation was posted.
	VerdictCapped = "capped"
	// VerdictHeld — the session carries an operator hold.
	VerdictHeld = "held"
	// VerdictSkipped — the row is not this leg's to act on this round.
	VerdictSkipped = "skipped"
	// VerdictCannotTell — a probe could not decide.
	VerdictCannotTell = "cannot-tell"
)

// The card's two options, as literals because the answer is compared against
// them. The operator's `ANSWERED:` carries the chosen content, and only
// `restart it` may kill.
const (
	// OptionRestart is the only answer that may run the restart.
	OptionRestart = "restart it"
	// OptionLeave is the answer that must leave the worker alone.
	OptionLeave = "leave it"
)

// RestartCap is two restarts with no progress — deliberately below
// `worker-keepalive.py`'s RESUME_CAP of 3, because a stalled tab is LIVE where a
// resume target is dead.
const RestartCap = 2

// Exit codes, identical to the Python's.
const (
	// ExitOK — the leg reached a verdict.
	ExitOK = 0
	// ExitRestartRefused — the answered restart was refused by the executor.
	ExitRestartRefused = 1
	// ExitUsage — the invocation could not be parsed.
	ExitUsage = 2
)

// ActionName is the `action=` value this row writes in the daemon log. It is the
// tick procedure's own name, not the script's filename, so the producer's line
// and the tick's line are the same line.
const ActionName = "stalled-tabs"

// Deps is everything this package reads from outside itself. Zero values resolve
// to the Python's own defaults, so a production caller passes DefaultDeps() and a
// test passes its own seams.
type Deps struct {
	// StateDir is the per-task state root (`SUPERVISOR_STALLED_TAB_STATE`).
	StateDir string
	// DryRunRefusal runs the unattended dry-run guard for one session and returns its
	// stdout and exit code; nil means the in-process port (`dryRunRefusal`).
	DryRunRefusal func(ctx context.Context, sessionID string) (stdout string, exit int)
	// AskPath is the attention-ask binary, the card store's CLI.
	AskPath string
	// Wrapper is the absolute `claude-wrapper` binary that performs the real restart.
	Wrapper string
	// HoldsCmd is the hold probe, a list so a test can point it at a fake.
	HoldsCmd []string
	// SnapshotPath is the fleet snapshot the row source reads.
	SnapshotPath string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Run executes one child process. nil means the real exec.
	Run func(ctx context.Context, name string, args ...string) (stdout, stderr string, code int, err error)
	// PollCard runs the in-process attention-ask poll for one item and returns its
	// stdout; nil means pkg/attentionaskpoll against the configured store.
	PollCard func(ctx context.Context, itemID string) string
	// TranscriptMtime returns the session transcript's modification time, or nil
	// when the session has no transcript on disk; nil means DefaultTranscriptMtime
	// over the Claude projects directory.
	TranscriptMtime func(ctx context.Context, sessionPrefix string) (*time.Time, error)
	// TaskStatus reads the task page's status. ok is false when the page could not
	// be read; nil means the default reader over the options' task page.
	TaskStatus func(ctx context.Context, options Options) (status string, ok bool)
	// SessionLive reports whether sessionID is live in the Claude session
	// registry. nil means the default reader over ~/.claude/sessions.
	SessionLive func(ctx context.Context, sessionID string) (bool, error)
}

// DefaultDeps resolves every path from the environment and the home directory,
// exactly as the Python does at import time.
//
// ⚠️ **`os.Getenv` here is the port's contract, not config drift.** These are the
// Python's own environment overrides (`CLAUDE_WRAPPER_BIN`,
// `SUPERVISOR_STALLED_TAB_STATE`, `FLEET_SNAPSHOT_PATH`), read at construction
// time so a test can point the leg at a fake; the same shape ships as
// `sessionholds.DefaultDeps`. This is not a k8s binary and binds no argument
// struct.
// serviceStateDir is this service's own state root for name, honouring XDG_STATE_HOME
// exactly as the Python script does, so the daemon and the scripts never read different
// trees.
func serviceStateDir(name string) string {
	return statehome.ServiceStateDir(name)
}

func DefaultDeps() Deps {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = filepath.Join(homeDir(), ".local", "bin", "claude-wrapper")
	}
	state := os.Getenv("SUPERVISOR_STALLED_TAB_STATE")
	if state == "" {
		state = serviceStateDir("stalled-tab")
	}
	snapshot := os.Getenv("FLEET_SNAPSHOT_PATH")
	if snapshot == "" {
		snapshot = filepath.Join(homeDir(), ".claude", "state", "fleet-snapshot.json")
	}
	return Deps{
		StateDir:     state,
		AskPath:      attentionaskbin.Bin(),
		Wrapper:      wrapper,
		HoldsCmd:     []string{wrapper, "session-holds"},
		SnapshotPath: snapshot,
		Now:          time.Now,
	}
}

// homeDir is the operator's home, or "." when it cannot be resolved.
func homeDir() string {
	home, err := statehome.HomeDir()
	if err != nil {
		return "."
	}
	return home
}

// resolved fills the zero-valued seams with their production implementations.
func (d Deps) resolved() Deps {
	defaults := DefaultDeps()
	if d.StateDir == "" {
		d.StateDir = defaults.StateDir
	}
	if d.AskPath == "" {
		d.AskPath = defaults.AskPath
	}
	if d.Wrapper == "" {
		d.Wrapper = defaults.Wrapper
	}
	if len(d.HoldsCmd) == 0 {
		d.HoldsCmd = []string{d.Wrapper, "session-holds"}
	}
	if d.SnapshotPath == "" {
		d.SnapshotPath = defaults.SnapshotPath
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Run == nil {
		d.Run = execRun
	}
	if d.TranscriptMtime == nil {
		d.TranscriptMtime = DefaultTranscriptMtime
	}
	if d.TaskStatus == nil {
		d.TaskStatus = defaultTaskStatus
	}
	if d.SessionLive == nil {
		d.SessionLive = defaultSessionLive
	}
	return d
}

// ProgressWindow is the transcript-freshness window the sweep already calls
// LIVE_WINDOW (`who-needs-me.py`: 5 min). A transcript written inside it means
// the worker is moving, so it must not be carded for a restart.
const ProgressWindow = 5 * time.Minute

// staleBeforePost returns the skip token when the row must not be carded right
// now: its task is completed/aborted, its session is gone from the live registry,
// or its transcript moved inside ProgressWindow. It returns "" when the row is
// still a card candidate, and also when a probe is unreadable — the sweep's own
// rule leaves an unreadable signal UNKNOWN and falls through to the stall
// classification.
//
// ⚠️ The task-status and liveness limbs are load-bearing together with the
// progress limb: the withdrawal pass closes a stale card on the same tick this
// leg runs, and without them the leg would spend the just-closed card and
// immediately post a fresh one for a task that is already completed or a session
// that is already gone.
func staleBeforePost(ctx context.Context, deps Deps, options Options) string {
	if deps.TaskStatus != nil {
		if status, ok := deps.TaskStatus(ctx, options); ok {
			switch strings.ToLower(strings.TrimSpace(status)) {
			case "completed", "aborted":
				return "task-ended (" + strings.ToLower(strings.TrimSpace(status)) + ")"
			}
		}
	}
	if deps.SessionLive != nil {
		if live, err := deps.SessionLive(ctx, options.SessionID); err == nil && !live {
			return "session-gone (the session is not in the live registry)"
		}
	}
	if progressing(ctx, deps, options.SessionID) {
		return "progressing (the transcript moved inside the progress window)"
	}
	return ""
}

// progressing reports whether the session's transcript moved inside
// ProgressWindow. A missing transcript or a failed read answers false — the
// sweep's own rule leaves that signal UNKNOWN and falls through to the stall
// classification, so the pre-post check does not suppress a card on an unreadable
// probe.
func progressing(ctx context.Context, deps Deps, sessionID string) bool {
	if deps.TranscriptMtime == nil {
		return false
	}
	mtime, err := deps.TranscriptMtime(ctx, sessionID)
	if err != nil || mtime == nil {
		return false
	}
	return deps.Now().Sub(*mtime) < ProgressWindow
}

// taskPagePath resolves the task page's file inside the options' tasks dir, or ""
// when it cannot be found. The dir may be absolute (the tick passes the resolved
// page dir) or relative to the vault.
func taskPagePath(options Options) string {
	directory := options.Dir
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(options.Vault, options.Dir)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return ""
	}
	want := strings.ToLower(options.Task) + ".md"
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) != want {
			continue
		}
		return filepath.Join(directory, entry.Name())
	}
	return ""
}

// defaultTaskStatus reads the `status:` key from the task page's frontmatter. ok
// is false when the page cannot be read.
func defaultTaskStatus(_ context.Context, options Options) (string, bool) {
	path := taskPagePath(options)
	if path == "" {
		return "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", true
	}
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			break
		}
		if value, ok := strings.CutPrefix(trimmed, "status:"); ok {
			return strings.Trim(strings.TrimSpace(value), `"'`), true
		}
	}
	return "", true
}

// defaultSessionLive reports whether sessionID is live in Claude Code's session
// registry (~/.claude/sessions/<pid>.json). An unreadable directory is an error,
// never "gone".
func defaultSessionLive(ctx context.Context, sessionID string) (bool, error) {
	if sessionID == "" {
		return false, nil
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return false, errors.Wrapf(ctx, err, "resolve home dir failed")
	}
	dir := filepath.Join(home, ".claude", "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "read session registry %s failed", dir)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			continue
		}
		var record struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if record.SessionID != sessionID {
			continue
		}
		if record.PID <= 0 {
			continue
		}
		killErr := unix.Kill(record.PID, 0)
		if killErr == nil || errors.Is(killErr, unix.EPERM) {
			return true, nil
		}
	}
	return false, nil
}

// Options is one invocation, exactly the Python's argparse surface.
type Options struct {
	// Vault is the vault root (`--vault`, required).
	Vault string
	// Task is the task page's stem (`--task`, required).
	Task string
	// Dir is the vault's tasks directory (`--dir`, default "25 Tasks").
	Dir string
	// SessionID is the stalled session (`--session-id`, required).
	SessionID string
	// StallCount is the sweep's reading; the row is only acted on at >= 2.
	StallCount int
}

// RunCLI dispatches one invocation and returns its exit code. argv excludes the
// program name. `probe` is not one of the Python's verbs: it is the producer SC2
// requires — a Go command that emits this row's own `action=stalled-tabs result=…`
// line, so the port is observable from outside the daemon.
func RunCLI(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	if len(argv) > 0 && argv[0] == "probe" {
		err := Probe(ctx, deps)
		fmt.Fprintln(out, ActionLine(err))
		if err != nil {
			return ExitUsage
		}
		return ExitOK
	}
	return Run(ctx, deps, argv, out, errOut)
}

// ActionLine renders the row's own producer line.
//
// `result=none` means the fleet snapshot read and parsed; `result=error` means it
// did not, which is the flip the row's verification drives by breaking the Go
// predicate.
func ActionLine(err error) string {
	if err == nil {
		return fmt.Sprintf("action=%s result=none", ActionName)
	}
	return fmt.Sprintf("action=%s result=error reason=%s", ActionName, err.Error())
}

// Probe reports whether the leg's own input — the fleet snapshot — is readable
// and parseable.
//
// ⚠️ **It is the predicate the row's verification breaks.** The tick reads this
// same snapshot before it can classify a single row, so an unreadable snapshot is
// exactly the state in which the leg is dead while a quiet `result=none` would
// hide it.
func Probe(ctx context.Context, deps Deps) error {
	deps = deps.resolved()
	raw, err := os.ReadFile(deps.SnapshotPath)
	if err != nil {
		return errors.Wrapf(ctx, err, "read fleet snapshot %s failed", deps.SnapshotPath)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return errors.Wrapf(ctx, err, "parse fleet snapshot %s failed", deps.SnapshotPath)
	}
	if sessions, present := document["sessions"]; present {
		if _, ok := sessions.(map[string]any); !ok {
			return errors.Errorf(ctx, "fleet snapshot %s carries a non-object `sessions`",
				deps.SnapshotPath)
		}
	}
	return nil
}

// Run parses argv and runs one leg, returning its exit code.
func Run(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	deps = deps.resolved()
	options, ok := parseArgs(argv)
	if !ok {
		fmt.Fprint(errOut, usage)
		return ExitUsage
	}
	return Leg(ctx, deps, options, out)
}

// Leg runs one leg with already-parsed options.
func Leg(ctx context.Context, deps Deps, options Options, out io.Writer) int {
	deps = deps.resolved()
	if options.StallCount < 2 {
		// Not this leg's row. Printing a verdict rather than nothing keeps "the leg
		// ran and found nothing" distinguishable from "the leg never ran".
		fmt.Fprintln(out, VerdictSkipped)
		fmt.Fprintf(out, "stall_count %d < 2\n", options.StallCount)
		return ExitOK
	}
	if held, reason := isHeld(ctx, deps, options.SessionID); held {
		fmt.Fprintln(out, VerdictHeld)
		fmt.Fprintln(out, reason)
		return ExitOK
	}
	return withLock(ctx, deps, options, out)
}

const usage = `usage: stalled-tab-restart [-h] --vault VAULT --task TASK [--dir DIR]
                             --session-id SESSION_ID
                             [--stall-count STALL_COUNT]

Report a stalled tab worker's refusal and hand its restart to the operator
through one card.

options:
  -h, --help            show this help message and exit
  --vault VAULT
  --task TASK           the task name (the page's stem)
  --dir DIR             the vault's tasks directory
  --session-id SESSION_ID
  --stall-count STALL_COUNT
                        the sweep's ` + "`stall_count`" + `; the row is only acted on at
                        >= 2
`

// parseArgs reads the five flags, honouring both `--flag value` and `--flag=value`
// exactly as argparse does.
func parseArgs(argv []string) (Options, bool) {
	options := Options{Dir: "25 Tasks"}
	have := map[string]bool{}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "-h" || arg == "--help" {
			return options, false
		}
		name, value, inline := strings.Cut(arg, "=")
		if !strings.HasPrefix(name, "--") {
			return Options{}, false
		}
		if !inline {
			if index+1 >= len(argv) {
				return Options{}, false
			}
			value = argv[index+1]
			index++
		}
		switch name {
		case "--vault":
			options.Vault = value
			have["vault"] = true
		case "--task":
			options.Task = value
			have["task"] = true
		case "--dir":
			options.Dir = value
		case "--session-id":
			options.SessionID = value
			have["session-id"] = true
		case "--stall-count":
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return Options{}, false
			}
			options.StallCount = parsed
		default:
			// ⚠️ An unknown flag is a usage error, never silently ignored: the tick
			// used to pass `--dry-run`, which this surface does not define, and
			// argparse's refusal is what kept the leg honest about it.
			return Options{}, false
		}
	}
	if !have["vault"] || !have["task"] || !have["session-id"] {
		return Options{}, false
	}
	return options, true
}

// state is one task's store entry.
type state struct {
	Restarts   int
	ProgressAt *float64
	Consumed   []string
	Declined   bool
	DeclinedAt *float64
	Escalated  *int
	CardItem   *string
}

// freshState is a task this leg has never seen.
func freshState() state {
	return state{Consumed: []string{}}
}

// answerValue strips the store's `{kind}: ` prefix.
//
// ⚠️ **The store does not print the bare label.** `attention-ask` renders an
// answer through `describe_one`, whose shape is `{kind}: {value}` — so an option
// click arrives as `option: restart it`. Comparing the raw content against
// `restart it` never matches, and because the mismatch falls into the leave-it
// branch, every operator approval is recorded as a decline and no restart ever
// runs. The kind prefix is stripped here, once.
func answerValue(content string) string {
	content = strings.TrimSpace(content)
	for _, kind := range []string{"option: ", "values: ", "text: "} {
		if strings.HasPrefix(content, kind) {
			return strings.TrimSpace(content[len(kind):])
		}
	}
	return content
}

// slugFor is a filesystem-safe key for a task name, stable across rounds.
func slugFor(task string) string {
	var builder strings.Builder
	for _, char := range strings.ToLower(task) {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9',
			char == '-', char == '_':
			builder.WriteRune(char)
		default:
			builder.WriteRune('-')
		}
	}
	cleaned := strings.Trim(builder.String(), "-")
	if len(cleaned) > 60 {
		cleaned = cleaned[:60]
	}
	if cleaned == "" {
		return sha1Hex(task)[:12]
	}
	return cleaned
}

// sha1Hex is the Python's `hashlib.sha1(...).hexdigest()`.
//
// ⚠️ **SHA-1 here is a PATH KEY, not a cryptographic primitive** — it names the
// per-vault state directory and the empty-slug fallback, and it must keep
// producing the Python's exact bytes: the state path is derived from
// `sha1(abspath(vault))[:10]`, so any other digest would orphan every existing
// task's restart count and decline record on the first tick after this lands.
// Nothing is authenticated or protected by it.
func sha1Hex(value string) string {
	sum := sha1.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

// statePath is this (vault, task) pair's store file.
func statePath(deps Deps, options Options) string {
	key := sha1Hex(absPath(options.Vault))[:10]
	return filepath.Join(deps.StateDir, key, slugFor(options.Task)+".json")
}

// absPath is Python's `os.path.abspath`.
func absPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return absolute
}

// legacyStatePath is the pre-move store (`~/.claude/state/stalled-tab/<key>/<slug>.json`),
// read as a fallback when the moved store does not exist yet so existing restart-cap
// and decline state is not lost. Empty when home cannot be resolved.
func legacyStatePath(options Options) string {
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	key := sha1Hex(absPath(options.Vault))[:10]
	return filepath.Join(home, ".claude", "state", "stalled-tab", key, slugFor(options.Task)+".json")
}

// readState returns the store and "", or a zero state and the reason it could not
// be read.
//
// ⚠️ **A present-but-unreadable store is NOT a fresh one.** Treating it as
// `restarts: 0` would reset the cap on any corrupt write, which is the fail-open
// direction: the cap exists to stop a restart loop, and a loop is exactly what a
// silently-reset counter permits. Absence is genuinely fresh.
func readState(deps Deps, options Options) (state, string) {
	path := statePath(deps, options)
	raw, err := os.ReadFile(path)
	if err != nil && os.IsNotExist(err) &&
		os.Getenv("SUPERVISOR_STALLED_TAB_STATE") == "" &&
		deps.StateDir == serviceStateDir("stalled-tab") {
		if legacy := legacyStatePath(options); legacy != "" {
			legacyRaw, legacyErr := os.ReadFile(legacy)
			switch {
			case legacyErr == nil:
				raw, err = legacyRaw, nil
			case !os.IsNotExist(legacyErr):
				return state{}, fmt.Sprintf("state unreadable: %v", legacyErr)
			}
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return freshState(), ""
		}
		return state{}, fmt.Sprintf("state unreadable: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return state{}, fmt.Sprintf("state unreadable: %v", err)
	}
	restarts, ok := intField(document["restarts"], 0)
	if !ok {
		return state{}, fmt.Sprintf("state restarts is %s, not int", typeName(document["restarts"]))
	}
	consumed, ok := stringListField(document["consumed"])
	if !ok {
		return state{}, "state consumed is not a list of strings"
	}
	// ⚠️ `progress_at` is compared with `>` against a float mtime. A JSON-valid
	// string (or list, or dict) raises there — an unhandled crash, not the
	// fail-closed `cannot-tell` this store discipline requires. It is validated
	// with the rest.
	progressAt, ok := optionalFloatField(document["progress_at"])
	if !ok {
		return state{}, fmt.Sprintf("state progress_at is %s, not a number",
			typeName(document["progress_at"]))
	}
	return state{
		Restarts:   restarts,
		ProgressAt: progressAt,
		Consumed:   consumed,
		Declined:   truthy(document["declined"]),
		DeclinedAt: mustOptionalFloat(document["declined_at"]),
		CardItem:   optionalStringField(document["card_item"]),
		Escalated:  mustOptionalInt(document["escalated"]),
	}, ""
}

// writeState stores one task's entry atomically, reporting whether it landed.
//
// **A failed write must stop the act, not be swallowed.** The consumed marker is
// written BEFORE the restart precisely so one answer cannot become a loop.
func writeState(deps Deps, options Options, entry state) bool {
	path := statePath(deps, options)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false
	}
	document := map[string]any{
		"restarts":    entry.Restarts,
		"progress_at": floatOrNil(entry.ProgressAt),
		"consumed":    entry.Consumed,
		"declined":    entry.Declined,
		"declined_at": floatOrNil(entry.DeclinedAt),
		"escalated":   intOrNil(entry.Escalated),
		"card_item":   stringOrNil(entry.CardItem),
	}
	payload, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return false
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// taskProgressStamp is the task page's mtime — the reset signal.
func taskProgressStamp(options Options) *float64 {
	// ⚠️ `os.path.join` lets an ABSOLUTE second component win, and the tick passes
	// `--dir <absolute page dir>` (`filepath.Dir(pagePath)` in the caller). A plain
	// `filepath.Join` would instead concatenate the vault NAME with that path
	// (`private-personal//Users/...`), the read would fail, and the cap reset would
	// never fire — a behaviour change from the Python this port replaces.
	directory := options.Dir
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(options.Vault, options.Dir)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	want := strings.ToLower(options.Task) + ".md"
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) != want {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		seconds := float64(info.ModTime().UnixNano()) / 1e9
		return &seconds
	}
	return nil
}

// The Python's own subprocess timeouts, per call site. A hung helper must read as
// `cannot-tell`, never as a hung tick.
const (
	// HoldsTimeout is `is_held`'s 30 s.
	HoldsTimeout = 30 * time.Second
	// RefusalTimeout is `refusal`'s 120 s.
	RefusalTimeout = 120 * time.Second
	// CardTimeout is `post_card`, `poll_card` and `escalate`'s 60 s.
	CardTimeout = 60 * time.Second
)

// pollAttentionCard runs the in-process attention-ask poll for one item under CardTimeout.
func pollAttentionCard(ctx context.Context, itemID string) string {
	runCtx, cancel := context.WithTimeout(ctx, CardTimeout)
	defer cancel()
	var out, errOut strings.Builder
	attentionaskpoll.Run(runCtx, attentionaskpoll.ConfigFromEnv(), []string{itemID}, &out, &errOut)
	return out.String()
}

// runChild executes one child process under the Python's own timeout.
func runChild(
	ctx context.Context, deps Deps, timeout time.Duration, name string, args ...string,
) (string, string, int, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return deps.Run(callCtx, name, args...)
}

// isHeld answers `(held, reason)`. A probe that cannot decide reads as held —
// never as clear.
//
// ⚠️ **A missing hold probe is unknown, not clear.** Posting a restart offer for
// a session the operator has held is the act the hold exists to prevent, and the
// card would sit there inviting it.
func isHeld(ctx context.Context, deps Deps, sessionID string) (bool, string) {
	if len(deps.HoldsCmd) == 0 || !fileExists(deps.HoldsCmd[0]) {
		return true, "hold probe absent"
	}
	args := append(append([]string{}, deps.HoldsCmd[1:]...), "is-held", sessionID)
	stdout, _, code, err := runChild(ctx, deps, HoldsTimeout, deps.HoldsCmd[0], args...)
	if err != nil {
		return true, "hold probe failed"
	}
	if code == 1 {
		return false, ""
	}
	if reason := strings.TrimSpace(stdout); reason != "" {
		return true, reason
	}
	return true, "held"
}

// refusal is `(exit_code, token, detail)` from the restart executor.
//
// Two mutually exclusive shapes, and the split IS the operator's 2026-11-12
// ruling:
//
//   - unattended — `--reason lapse --dry-run`. The token is what the round
//     reports; nothing is signalled, so a row that flipped to `idle` between the
//     sweep and this call cannot be restarted by a round that was only trying to
//     report a refusal.
//   - answered — `--restart-allow-busy`. This is the ONE call site that may pass
//     the lift, reached only from the operator's `ANSWERED:` on this session's
//     own card.
//
// The token is read from the executor's OWN output, never composed here.
func refusal(
	ctx context.Context, deps Deps, sessionID string, dryRun, lift bool,
) (code *int, token, detail string) {
	var stdout, stderr string
	var exit int
	var err error
	if dryRun {
		// ⚠️ The DRY RUN runs the in-process guard (the port of restart-worker.py's
		// `--dry-run` entry point): it reports the token and signals nothing.
		runCtx, cancel := context.WithTimeout(ctx, RefusalTimeout)
		defer cancel()
		if deps.DryRunRefusal != nil {
			stdout, exit = deps.DryRunRefusal(runCtx, sessionID)
		} else {
			stdout, exit = dryRunRefusal(runCtx, sessionID)
		}
	} else {
		args := []string{"--restart-session", sessionID, "--restart-reason", "lapse"}
		if lift {
			args = append(args, "--restart-allow-busy")
		}
		stdout, stderr, exit, err = runChild(ctx, deps, RefusalTimeout, deps.Wrapper, args...)
	}
	if err != nil {
		return nil, VerdictCannotTell, err.Error()
	}
	if exit == 0 {
		body := strings.TrimSpace(stdout)
		if dryRun {
			return &exit, "would-restart", body
		}
		// The `✅` line is what happened; the header above it names the session that
		// DIED. A JSON reply has no such line and is reported verbatim.
		lines := strings.Split(body, "\n")
		for index := len(lines) - 1; index >= 0; index-- {
			if line := strings.TrimSpace(lines[index]); strings.HasPrefix(line, "✅") {
				return &exit, "ok", line
			}
		}
		return &exit, "ok", body
	}
	if dryRun {
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		first := VerdictCannotTell
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			first = strings.TrimSpace(lines[0])
		}
		second := ""
		if len(lines) > 1 {
			second = strings.TrimSpace(lines[1])
		}
		return &exit, first, second
	}
	// A refusal answers `restart: daemon returned 400: {"error": {… "message":
	// "<token>: <detail>"}}`, so the token is the first word of the message. An
	// unparseable body keeps the raw text.
	blob := stdout + stderr
	token, detail = "restart-refused", strings.TrimSpace(blob)
	if start := strings.Index(blob, "{"); start >= 0 {
		var payload struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(blob[start:]), &payload) == nil && payload.Error.Message != "" {
			detail = payload.Error.Message
			token = strings.TrimSpace(strings.SplitN(detail, ":", 2)[0])
			if token == "" {
				token = "restart-refused"
			}
		}
	}
	return &exit, token, detail
}

// cardKey is the dedup key, carrying a generation so a repeat stall is re-asked.
//
// ⚠️ **A bare `stuck-tab:<slug>` would ask the operator once, ever.** The store
// dedups on producer + key, so after the first card is answered and consumed, a
// later stall of the same task would resolve to that same item and the operator
// would never be asked again.
//
// ⚠️ **The generation is the RESTART count only — never the consumed count.**
// Answering `leave it` consumes the card, which would change the key and mint a
// fresh card on the very next round.
func cardKey(task string, entry state) string {
	return fmt.Sprintf("stuck-tab:%s:%d", slugFor(task), entry.Restarts)
}

// postCard posts ONE card for this session. Returns its item id, or "".
func postCard(
	ctx context.Context, deps Deps, options Options, tokenDetail string, entry state,
) string {
	if !fileExists(deps.AskPath) {
		return ""
	}
	stdout, _, code, err := runChild(ctx, deps, CardTimeout, deps.AskPath, "post",
		"--dedup-key", cardKey(options.Task, entry),
		// A stable producer id: the poster is not always the session that polls.
		"--producer-id", "stalled-tab:"+slugFor(options.Task),
		// ⚠️ This producer is the wrapper keepalive tick, not a session: declaring
		// `cron` is what makes attention-controller derive the card's delivery as
		// `not_deliverable` instead of `failed` (the target is not a session id) and
		// keeps the answer from being held open waiting for a delivery arm that can
		// never run, so `poll` returns ANSWERED.
		"--producer-kind", "cron",
		"--payload", fmt.Sprintf(
			"STALLED TAB WORKER: %s (%s) has made no progress for 2+ sweeps. %s "+
				"Restart it now? This starts a FRESH session bound to this task.",
			options.Task, truncate(options.SessionID, 8), tokenDetail),
		"--option", OptionRestart, "--option", OptionLeave,
		"--recommend", OptionRestart, "--interrupt-class", "pick",
	)
	if err != nil || code != 0 {
		return ""
	}
	// ⚠️ The id is on the `ITEM_ID:` line, and `post` prints a SECOND line (`POLL:
	// python3 attention-ask poll <id>`) after it. Reading the last line yields
	// that command, `poll` then answers `cannot-tell` forever, and the leg reports
	// `carded` every round while never restarting anything.
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "ITEM_ID:") {
			return strings.TrimSpace(line[len("ITEM_ID:"):])
		}
	}
	return ""
}

// pollCard is `(verdict, content)` for this item.
//
// Only `ANSWERED` releases the gate. A declined or hidden card is NOT an answer,
// and neither is a probe that failed.
//
// ⚠️ **`ANSWERED` alone is not permission to kill.** The caller compares
// `content`.
func pollCard(ctx context.Context, deps Deps, itemID string) (string, string) {
	if itemID == "" {
		return VerdictCannotTell, ""
	}
	var stdout string
	if deps.PollCard != nil {
		stdout = deps.PollCard(ctx, itemID)
	} else {
		stdout = pollAttentionCard(ctx, itemID)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	head := ""
	if len(lines) > 0 {
		head = strings.TrimSpace(lines[0])
	}
	for _, word := range []string{
		"ANSWERED", "DECLINED", "HIDDEN", "OPEN", "NOT_OPERATOR_ANSWERED",
	} {
		if !strings.HasPrefix(head, word) {
			continue
		}
		if word == "NOT_OPERATOR_ANSWERED" {
			// The card is closed without a usable answer — a producer withdrawal or an
			// ack clear. Distinct from a probe failure, so the leg can spend the card
			// instead of polling it forever.
			return "NOT_OPERATOR_ANSWERED", ""
		}
		if word != "ANSWERED" {
			return word, ""
		}
		if strings.HasPrefix(head, "ANSWERED:") {
			return word, strings.TrimSpace(head[len("ANSWERED:"):])
		}
		return word, ""
	}
	return VerdictCannotTell, ""
}

// escalate posts one escalation card once the cap is spent.
func escalate(ctx context.Context, deps Deps, options Options, restarts int) bool {
	if !fileExists(deps.AskPath) {
		return false
	}
	// The generation is the restart count, exactly as cardKey's is: after a
	// progress reset the cap can be spent again, and a bare slug would resolve to
	// the already-consumed escalation and never re-alert.
	_, _, code, err := runChild(ctx, deps, CardTimeout, deps.AskPath, "post",
		"--dedup-key", fmt.Sprintf("stuck-tab-capped:%s:%d", slugFor(options.Task), restarts),
		"--payload", fmt.Sprintf(
			"STALLED TAB WORKER CAP: %s (%s) has been restarted %d times with no "+
				"progress. No further restart will run automatically. This needs a person.",
			options.Task, truncate(options.SessionID, 8), restarts),
		"--option", "acknowledge", "--recommend", "acknowledge",
		"--interrupt-class", "ack",
	)
	return err == nil && code == 0
}

// withLock serialises two rounds on one task before acting.
//
// ⚠️ **The store is a read-modify-write across a subprocess boundary.** Between
// the read and the write this leg spawns the card store and the restart executor,
// which takes seconds; two rounds overlapping on the same task would both read
// `restarts: 0` and both restart the worker — the cap bypassed by timing rather
// than by logic. A non-blocking lock makes the loser report `cannot-tell` and try
// again next round.
func withLock(ctx context.Context, deps Deps, options Options, out io.Writer) int {
	lockPath := statePath(deps, options) + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintf(out, "the task lock could not be opened: %v\n", err)
		return ExitOK
	}
	handle, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintf(out, "the task lock could not be opened: %v\n", err)
		return ExitOK
	}
	defer handle.Close()
	if err := unix.Flock(int(handle.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintln(out, "another round holds this task's lock")
		return ExitOK
	}
	defer func() { _ = unix.Flock(int(handle.Fd()), unix.LOCK_UN) }()
	return act(ctx, deps, options, out)
}

// act is one leg's whole decision, run under the task lock.
func act(ctx context.Context, deps Deps, options Options, out io.Writer) int {
	entry, stateError := readState(deps, options)
	if stateError != "" {
		// Fail closed: a corrupt store could hide a spent cap or a consumed card,
		// and both of those exist to stop a restart.
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintln(out, stateError)
		return ExitOK
	}

	stamp := taskProgressStamp(options)
	if stamp != nil && entry.ProgressAt != nil && *stamp > *entry.ProgressAt {
		// Progress since the last restart resets the cap — the same reset condition
		// `worker-keepalive.py` uses.
		entry.Restarts = 0
		// ⚠️ A stale decline must not survive the generation change. Left in place,
		// a `leave it` recorded at generation N silences every later episode that
		// reaches N again — the leg goes permanently quiet on the one row it exists
		// for.
		entry.Declined = false
		entry.DeclinedAt = nil
		entry.Escalated = nil
		// ⚠️ **Advance `progress_at` too, or this branch fires EVERY round.** The
		// reset condition is `stamp > progress_at`; leaving it where it was keeps
		// that true on the next round, so the reset re-runs, clears the decline
		// again, and the card is re-posted forever after any progress following a
		// restart.
		entry.ProgressAt = stamp
		if !writeState(deps, options, entry) {
			fmt.Fprintln(out, VerdictCannotTell)
			fmt.Fprintln(out, "the cap reset could not be recorded")
			return ExitOK
		}
	}

	code, token, detail := refusal(ctx, deps, options.SessionID, true, false)
	if code == nil {
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintln(out, detail)
		return ExitOK
	}

	if *code == 0 {
		// A dry run that passes means the row is no longer busy — the stall cleared
		// between the sweep and this call. Leave it.
		fmt.Fprintln(out, VerdictSkipped)
		fmt.Fprintln(out, "not-busy (the dry run would have restarted it)")
		return ExitOK
	}

	if token != "busy-target" {
		// Every other refusal is the row's answer for this round. The token is
		// quoted from the invocation, never composed here.
		fmt.Fprintln(out, VerdictSkipped)
		fmt.Fprintln(out, token)
		return ExitOK
	}

	if entry.Restarts >= RestartCap {
		// ⚠️ **The escalation is remembered in OUR store, for the same reason a
		// decline is:** the attention store's suppression is open-scoped, so once
		// `acknowledge` is answered the fixed key mints a NEW card on the next round
		// and the operator is re-alerted every tick. One escalation per spent cap.
		if entry.Escalated != nil && *entry.Escalated == entry.Restarts {
			fmt.Fprintln(out, VerdictCapped)
			fmt.Fprintf(out, "%d restarts with no progress (already escalated)\n", entry.Restarts)
			return ExitOK
		}
		// A failed escalation post must not print `capped` as though the operator had
		// been told.
		if !escalate(ctx, deps, options, entry.Restarts) {
			fmt.Fprintln(out, VerdictCannotTell)
			fmt.Fprintf(out, "%d restarts with no progress, and the escalation card "+
				"could not be posted\n", entry.Restarts)
			return ExitOK
		}
		restarts := entry.Restarts
		entry.Escalated = &restarts
		_ = writeState(deps, options, entry)
		fmt.Fprintln(out, VerdictCapped)
		fmt.Fprintf(out, "%d restarts with no progress\n", entry.Restarts)
		return ExitOK
	}

	// ⚠️ The store's suppression is OPEN-scoped, so a `leave it` must live in our
	// own store — otherwise the operator is re-asked every round. ⚠️ Anchored on
	// the task page's mtime, not the restart generation. ⚠️ The flag and the mtime
	// are BOTH needed: `declined_at` alone loses the decline when the page cannot be
	// resolved.
	if entry.Declined {
		if entry.DeclinedAt == nil || stamp == nil || *stamp <= *entry.DeclinedAt {
			fmt.Fprintln(out, VerdictCarded)
			fmt.Fprintln(out, "the operator declined this episode and the task has not moved since")
			return ExitOK
		}
	}

	// ⚠️ Poll the card a PREVIOUS round posted, never the one this round just made:
	// posting and polling in the same round can only read `OPEN`, and open-scoped
	// dedup then mints a NEW item next round, so `ANSWERED` is unreachable.
	item := ""
	if entry.CardItem != nil {
		item = *entry.CardItem
	}
	if item != "" && contains(entry.Consumed, item) {
		item = ""
	}
	var verdict, answer string
	if item != "" {
		verdict, answer = pollCard(ctx, deps, item)
		switch verdict {
		case "NOT_OPERATOR_ANSWERED":
			// The card was closed without a usable answer — the stalled-tabs
			// withdrawal pass retired it (task ended, session gone, worker moved) or
			// it was acked clear. Spend it so a later stall posts a fresh card; never
			// restart on it.
			entry.CardItem = nil
			if !writeState(deps, options, entry) {
				fmt.Fprintln(out, VerdictCannotTell)
				fmt.Fprintln(out, "the withdrawn card could not be recorded")
				return ExitOK
			}
			item = ""
		case "DECLINED", "HIDDEN":
			// ⚠️ A terminal card must be SPENT, not re-polled: leaving `card_item` set
			// makes every later round poll this dead item and never post or restart.
			entry.Declined = true
			entry.DeclinedAt = stamp
			entry.CardItem = nil
			if !writeState(deps, options, entry) {
				fmt.Fprintln(out, VerdictCannotTell)
				fmt.Fprintln(out, "the closed card could not be recorded")
				return ExitOK
			}
			fmt.Fprintln(out, VerdictCarded)
			fmt.Fprintf(out, "card %s closed as %s; not re-asked this episode\n", item, verdict)
			return ExitOK
		case "ANSWERED":
			// The operator's answer — acted on below.
		default:
			fmt.Fprintln(out, VerdictCarded)
			fmt.Fprintf(out, "card %s is %s\n", item, verdict)
			return ExitOK
		}
	}
	if item == "" {
		// ⚠️ Re-check the row immediately before posting: the sweep that classified
		// it ran up to a tick ago, and a worker that moved since — or whose task
		// ended or session exited — must not be carded for a restart the operator
		// would click.
		if skip := staleBeforePost(ctx, deps, options); skip != "" {
			fmt.Fprintln(out, VerdictSkipped)
			fmt.Fprintln(out, skip)
			return ExitOK
		}
		item = postCard(ctx, deps, options, detail, entry)
		if item == "" {
			fmt.Fprintln(out, VerdictCannotTell)
			fmt.Fprintln(out, "the card could not be posted")
			return ExitOK
		}
		posted := item
		entry.CardItem = &posted
		if !writeState(deps, options, entry) {
			fmt.Fprintln(out, VerdictCannotTell)
			fmt.Fprintln(out, "the card id could not be recorded, so its answer could never be read")
			return ExitOK
		}
		fmt.Fprintln(out, VerdictCarded)
		fmt.Fprintf(out, "card %s posted; its answer is read next round\n", item)
		return ExitOK
	}

	if contains(entry.Consumed, item) {
		// Once per card, marked before the act: an answer must never become a loop.
		fmt.Fprintln(out, VerdictCarded)
		fmt.Fprintf(out, "card %s was already consumed\n", item)
		return ExitOK
	}

	if answerValue(answer) != OptionRestart {
		// `ANSWERED` alone is not permission to kill — the operator chose LEAVE.
		entry.Consumed = append(entry.Consumed, item)
		// Remembered in OUR store: the attention store drops the suppression once
		// the card is answered.
		entry.Declined = true
		entry.DeclinedAt = stamp
		// The card is spent, so the next episode posts a fresh one.
		entry.CardItem = nil
		if !writeState(deps, options, entry) {
			fmt.Fprintln(out, VerdictCannotTell)
			fmt.Fprintln(out, "the answer could not be recorded")
			return ExitOK
		}
		fmt.Fprintln(out, VerdictCarded)
		fmt.Fprintf(out, "card %s answered '%s' — not restarting\n", item, answer)
		return ExitOK
	}

	entry.Consumed = append(entry.Consumed, item)
	if !writeState(deps, options, entry) {
		// ⚠️ The marker is written BEFORE the act. If it cannot be written, the act
		// must not run: the card still reads `ANSWERED`, so a restart here would
		// repeat every round.
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintln(out, "the restart could not be recorded, so nothing was restarted")
		return ExitOK
	}

	// The real restart: the operator's answer IS the judgement the ruling requires,
	// so this is the only call site that passes the lift.
	code, token, detail = refusal(ctx, deps, options.SessionID, false, true)
	if code == nil || *code != 0 {
		// ⚠️ The cap is charged AFTER the restart, never before. A refused restart
		// that still spent the cap would silently reduce how many attempts the
		// operator gets for a failure they never caused.
		fmt.Fprintln(out, VerdictCannotTell)
		fmt.Fprintln(out, strings.TrimSpace(fmt.Sprintf("restart refused: %s %s", token, detail)))
		return ExitRestartRefused
	}

	entry.Restarts++
	entry.ProgressAt = stamp
	// The generation advanced, so the previous episode's decline and escalation are
	// spent, and its card is spent with them.
	entry.Declined = false
	entry.DeclinedAt = nil
	entry.CardItem = nil
	entry.Escalated = nil
	if !writeState(deps, options, entry) {
		// The consumed marker already landed, so this cannot become a loop; what is
		// lost is the cap charge. Reported rather than swallowed.
		fmt.Fprintln(out, VerdictRestart)
		fmt.Fprintln(out, detail)
		fmt.Fprintln(out,
			"⚠️ the cap charge could not be recorded — the next round may allow one more")
		return ExitOK
	}
	fmt.Fprintln(out, VerdictRestart)
	fmt.Fprintln(out, detail)
	return ExitOK
}

// execRun is the real child-process runner.
//
// ⚠️ **It logs nothing, on purpose.** The Python's `subprocess.run` calls logged
// nothing either, and this package's contract is identical stdout — a log line
// per child would be a behaviour change. The outcome is not lost: every verdict
// this leg prints is derived from these calls, and the tick writes it as
// `action=stalled-tabs result=…`.
func execRun(
	ctx context.Context, name string, args ...string,
) (string, string, int, error) {
	command := exec.CommandContext(ctx, name, args...)
	var stdout strings.Builder
	var stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return stdout.String(), stderr.String(), -1,
				errors.Wrapf(ctx, ctxErr, "run %s cancelled", name)
		}
		return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), -1,
		errors.Wrapf(ctx, err, "run %s failed: %s", name, strings.TrimSpace(stderr.String()))
}

// NewRunner builds the in-process `KeepaliveScriptRunner` the tick uses, so the
// daemon calls this package instead of execing the script.
//
// It keeps the runner's `(stdout, code, err)` shape, so the row source is
// unchanged apart from the constructor.
func NewRunner(deps Deps) func(ctx context.Context, args ...string) (string, int, error) {
	return func(ctx context.Context, args ...string) (string, int, error) {
		var out strings.Builder
		var errOut strings.Builder
		code := Run(ctx, deps, args, &out, &errOut)
		return out.String(), code, nil
	}
}

// contains reports whether values holds want.
func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// truncate keeps the first n characters of value.
func truncate(value string, n int) string {
	if len(value) <= n {
		return value
	}
	return value[:n]
}

// fileExists reports whether path is present.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// typeName names a JSON value's type the way the Python's error text does.
func typeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		return "float"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// intField reads a JSON integer, or fallback when the key is absent.
func intField(value any, fallback int) (int, bool) {
	if value == nil {
		return fallback, true
	}
	number, ok := value.(float64)
	if !ok {
		return 0, false
	}
	if number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}

// stringListField reads a JSON list of strings.
func stringListField(value any) ([]string, bool) {
	if value == nil {
		return []string{}, true
	}
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		values = append(values, text)
	}
	return values, true
}

// optionalFloatField reads a JSON number or null.
func optionalFloatField(value any) (*float64, bool) {
	if value == nil {
		return nil, true
	}
	number, ok := value.(float64)
	if !ok {
		return nil, false
	}
	return &number, true
}

// mustOptionalFloat is optionalFloatField for a field the Python does not validate.
func mustOptionalFloat(value any) *float64 {
	number, ok := optionalFloatField(value)
	if !ok {
		return nil
	}
	return number
}

// optionalStringField reads a JSON string or null.
func optionalStringField(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

// mustOptionalInt is intField for a field the Python does not validate.
func mustOptionalInt(value any) *int {
	number, ok := intField(value, 0)
	if !ok {
		return nil
	}
	return &number
}

// truthy is Python's truthiness for the `declined` flag.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// floatOrNil renders a pointer for the JSON document.
func floatOrNil(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

// intOrNil renders a pointer for the JSON document.
func intOrNil(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// stringOrNil renders a pointer for the JSON document.
func stringOrNil(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
