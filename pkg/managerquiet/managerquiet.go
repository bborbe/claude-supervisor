// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerquiet is the Go home of `scripts/manager-quiet.py` — the
// zero-runnable-tasks check for ONE manager's subject.
//
// A subject manager whose subject has nothing left to drive keeps paying a
// full-context model call every tick until the operator stands it down by hand.
// This package is that check.
//
// It is a COUNTER, not a verdict. One quiet tick is ordinary — a round may land
// between two writes. Only QuietTicksToStandDown consecutive quiet ticks mean the
// subject has gone quiet, and the count lives on disk because ticks outlive the
// process.
//
// ⚠️ A tick is identified by `<slug>.cadence`'s mtime, never by the call: the
// count records which tick it belongs to, so a second read of the same tick is
// inert. Counting invocations instead stands a subject down EARLY, and early is
// the one direction that loses work silently.
//
// ⚠️ It fails toward ARMED, never toward stood-down. A task this check cannot
// prove quiet is counted runnable, and one runnable task resets the counter to
// zero. A manager left armed on a quiet subject wastes a model call; a manager
// stood down on a subject that still had work silently stops driving it and
// nothing announces the loss.
//
// The three sibling scripts the Python loaded by path are NOT loaded here. Every
// function it called already has a Go implementation:
//
//   - `defer-date.py` -> pkg.ParseDeferDate / pkg.DeferState / pkg.Display / pkg.AsNow
//   - `manager-predispatch.py` -> sweepgate.SplitFrontmatter / FMScalar /
//     ResolveSubject / ResolveTracked / BlockerStatuses / ApplyBlockedUpstream.
//     Its `vault_root_error` had no Go home and is VaultRootError here.
//   - `close-worker.py` -> pkg.NewLiveSpawnedWorkers, injected as LiveWorkerReader.
//
// No Python hop is left: the package imports only Go packages.
package managerquiet

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// QuietTicksToStandDown is how many CONSECUTIVE quiet ticks mean the subject has
// gone quiet. Mirrors `manager-quiet.py:130`.
const QuietTicksToStandDown = 2

// DefaultStateDirParts is where the counter lives by default when XDG_STATE_HOME is
// unset, relative to the user's home — beside the `<slug>.cadence` / `<slug>.arms` /
// `<slug>.stopped` files manager-liveness already owns. Same namespace, same slug —
// deliberately, so the two readers cannot disagree about which subject a file
// describes. The sweep-gate folder moved off `~/.claude/state` into this service's
// own state root, so the default is `~/.local/state/claude-supervisor/sweep-gate`.
var DefaultStateDirParts = []string{".local", "state", "claude-supervisor", "sweep-gate"}

// StateDirEnv overrides DefaultStateDirParts.
const StateDirEnv = "MANAGER_LIVENESS_STATE_DIR"

// ExemptKey is the subject-page marker that keeps a wake-counted subject off
// `sleep-until`. Its value IS the reason, echoed verbatim on the `Exempt:` line.
const ExemptKey = "quiet_check_exempt"

// Verdict words. The caller parses these; a change here breaks every consumer.
const (
	VerdictArmed      = "armed"
	VerdictSleepUntil = "sleep-until"
	VerdictSelfClose  = "self-close"
	VerdictStoodDown  = "stood-down"
)

// Exit codes. 2 is the unreadable arm, never a boolean.
const (
	ExitOK         = 0
	ExitUnreadable = 2
)

// noTick is the sentinel ReadQuietState returns when the stored counter carries
// no tick — the pre-tick-key format, or an absent/unreadable file.
const noTick int64 = -1

var (
	// terminalStatuses are excluded from the set entirely.
	terminalStatuses = map[string]bool{"completed": true, "aborted": true}
	// unsurfacedStatuses are quiet rather than runnable: the manager drives none.
	//
	// ⚠️ `next` is NOT here. `vault-cli task approve` writes `phase: todo ->
	// planning` and deliberately leaves `status` at `next`, so an approved,
	// never-started row carries `status: next`. Counting it quiet made a subject
	// full of approved rows read as empty, and the stand-down counter then retired
	// the manager that had just approved them.
	unsurfacedStatuses = map[string]bool{"backlog": true, "hold": true}
)

// unapprovedPhase is the operator's approval boundary: a row at `phase: todo` is
// waiting on a human by construction.
const unapprovedPhase = "todo"

// subjectDirnames are the two folders a subject page can live in. Repeated from
// sweepgate.ResolveSubject so the marker's page lookup agrees with that
// resolution rather than inventing a third convention.
var subjectDirnames = []string{"24 Goals", "23 Topics"}

// vaultMarkers are the two directories a vault root must hold. A root holding
// neither is not a vault this gate can read.
var vaultMarkers = []string{"24 Goals", "23 Topics"}

// LiveWorkerReader reports how many live workers a session spawned.
//
// `ok` is false when the count could NOT be taken — an unreadable ledger or a
// caller with no session id. The verdict treats that as ARMED, never a close: a
// close on an unconfirmed count is the one direction that orphans.
type LiveWorkerReader func(ctx context.Context, sessionID string) (count int, ok bool)

// RowVerdict is `classify`'s answer for one tracked row.
type RowVerdict struct {
	// Kind is "terminal", "quiet" or "runnable".
	Kind string
	// Defer carries the row's future `defer_date` when it has one, so the reopen
	// trigger can be named from the SAME read that decided the verdict.
	Defer string
	// Blocked carries the unmet blocker names, for the same reason.
	Blocked []string
	// Unapproved is true for a row sitting at `phase: todo`. Carried separately
	// from Defer because the two answer different questions: a date will reopen
	// the row, an approval will not.
	Unapproved bool
}

// Exemption is the subject page's wake-counted marker.
type Exemption struct {
	// Reason is the marker's own value, echoed verbatim.
	Reason string
	// Pages are the subject pages that carried it.
	Pages []string
}

// Seen is one surveyed subject.
type Seen struct {
	Runnable   []string
	Quiet      []string
	Terminal   []string
	Defer      map[string]string
	Blocked    map[string][]string
	Unapproved []string
	Exempt     Exemption
	// LiveWorkers is the live-worker count for this session, or nil when it
	// could not be taken.
	LiveWorkers *int
}

// Result is Tick's answer.
type Result struct {
	Subject          string
	Slug             string
	Runnable         []string
	Quiet            []string
	Terminal         []string
	ConsecutiveQuiet int
	Verdict          string
	Trigger          string
	Exempt           Exemption
}

// Options carries the caller's resolved inputs.
type Options struct {
	// Vault is the absolute vault root.
	Vault string
	// Subject is the goal or topic name.
	Subject string
	// Today is the instant a defer_date is compared against.
	Today time.Time
	// StateDir overrides DefaultStateDirParts when non-empty.
	StateDir string
	// Record writes the counter. False answers the same question WITHOUT
	// writing, reporting the STORED count — a read-only caller must not advance
	// the stand-down counter.
	Record bool
	// LiveWorkers reads this session's live-worker count. Nil means the count
	// could not be taken, which the verdict treats as ARMED.
	LiveWorkers LiveWorkerReader
	// SessionID is this session's own id, passed to LiveWorkers.
	SessionID string
	// Stderr receives the invalid-defer note. Nil discards it.
	Stderr io.Writer
	// Subjects resolves goal and topic pages. Required — see sweepgate.ErrNoSubjectSource.
	Subjects sweepgate.SubjectSource
	// Tasks reads the tracked task rows. Required — see sweepgate.ErrNoTaskSource.
	Tasks sweepgate.TaskSource
}

// VaultRootError returns a message when `vault` is not a vault root, else "".
//
// A vault NAME is a relative path, so it resolves against the caller's cwd: from
// the vault's own directory it names nothing and every subject reads as a
// missing page, while from the vault's parent it silently resolves to whatever
// `<cwd>/<name>` is. Both are caller errors, and reporting either as an
// unresolvable SUBJECT sends the reader hunting for a page that is present on
// disk.
//
// Ported from `manager-predispatch.py:vault_root_error`, which had no Go home.
func VaultRootError(vault string) string {
	if !filepath.IsAbs(vault) {
		return fmt.Sprintf(
			"--vault must be an absolute path: %q — a relative path (a vault NAME "+
				"included) resolves against the caller's cwd, so the same call gates a "+
				"different tree depending on where it runs", vault,
		)
	}
	if info, err := os.Stat(vault); err != nil || !info.IsDir() {
		return fmt.Sprintf("--vault is not a directory: %q", vault)
	}
	for _, marker := range vaultMarkers {
		if info, err := os.Stat(filepath.Join(vault, marker)); err == nil && info.IsDir() {
			return ""
		}
	}
	return fmt.Sprintf(
		"--vault is not a vault root: %q — it holds no %q or %q",
		vault, vaultMarkers[0], vaultMarkers[1],
	)
}

// ResolveStateDir expands the state dir, honouring the environment override.
func ResolveStateDir(override string) string {
	if override != "" {
		return expandHome(override)
	}
	if fromEnv := os.Getenv(StateDirEnv); fromEnv != "" {
		return expandHome(fromEnv)
	}
	return defaultStateDir()
}

// defaultStateDir is this service's own state root for the sweep-gate folder:
// `$XDG_STATE_HOME/claude-supervisor/sweep-gate`, else DefaultStateDirParts under the
// user's home — the directory manager-liveness owns and `manager-quiet.py` reads.
func defaultStateDir() string {
	if base := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); base != "" {
		return filepath.Join(base, "claude-supervisor", "sweep-gate")
	}
	home, err := statehome.HomeDir()
	if err != nil {
		return filepath.Join(DefaultStateDirParts...)
	}
	return filepath.Join(append([]string{home}, DefaultStateDirParts...)...)
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// QuietPath is `<state_dir>/<slug>.quiet`.
func QuietPath(slug, stateDir string) string {
	return filepath.Join(stateDir, slug+".quiet")
}

// CadencePath is the tick record for one subject.
//
// ⚠️ **The branch prefix is load-bearing.** The live state dir carries
// `<branch>--<slug>.cadence` — `sweepgate.CadencePath` and `crashed_managers.go`
// both use that shape, and `crashed_managers.go` calls the flat `<slug>.cadence`
// the *legacy pre-split* name. The Python's `manager-quiet.py` read the flat
// name, which no longer matches anything manager-liveness writes, so its
// tick-dedupe never fired in production. Reading the flat name first here would
// reproduce that: every read of one tick would count as a new tick and stand a
// subject down early, the one direction that loses work silently.
func CadencePath(branch, slug, stateDir string) string {
	return filepath.Join(stateDir, branch+"--"+slug+".cadence")
}

// legacyCadencePath is the pre-split flat name, still accepted as a fallback so
// a counter written before the split keeps its tick identity.
func legacyCadencePath(slug, stateDir string) string {
	return filepath.Join(stateDir, slug+".cadence")
}

// TickKey is the identity of the CURRENT tick: the mtime of the cadence record.
//
// The manager arms at the head of every round, so that file's mtime marks the
// tick a call belongs to — which is what makes a second read of the same tick
// recognisable. ok is false when there is no cadence file: a subject with no loop
// has no tick to be counted against.
func TickKey(branch, slug, stateDir string) (int64, bool) {
	for _, path := range []string{
		CadencePath(branch, slug, stateDir),
		legacyCadencePath(slug, stateDir),
	} {
		info, err := os.Stat(path)
		if err == nil {
			return info.ModTime().Unix(), true
		}
	}
	return 0, false
}

// ReadQuietState returns (count, tick) for one subject.
//
// Unreadable reads as 0, never as a large number: a corrupt counter must restart
// the count, not hand the caller a stand-down it did not earn. A bare integer is
// the pre-tick-key format and reads as noTick, so a counter written by an older
// version still counts — it simply cannot tell a re-read from a new tick.
func ReadQuietState(slug, stateDir string) (count int, tick int64) {
	raw, err := os.ReadFile(QuietPath(slug, stateDir))
	if err != nil {
		return 0, noTick
	}
	text := strings.TrimSpace(string(raw))
	if parsed, convErr := strconv.Atoi(text); convErr == nil {
		return max(0, parsed), noTick
	}
	var decoded struct {
		Count *int   `json:"count"`
		Tick  *int64 `json:"tick"`
	}
	if jsonErr := json.Unmarshal([]byte(text), &decoded); jsonErr != nil ||
		decoded.Count == nil || decoded.Tick == nil {
		return 0, noTick
	}
	return max(0, *decoded.Count), *decoded.Tick
}

// WriteQuietState persists the counter, atomically.
func WriteQuietState(
	ctx context.Context, slug string, count int, tick int64, stateDir string,
) error {
	path := QuietPath(slug, stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create state dir %s", filepath.Dir(path))
	}
	body, err := json.Marshal(struct {
		Tick  int64 `json:"tick"`
		Count int   `json:"count"`
	}{Tick: tick, Count: count})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal quiet state for %s", slug)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(body, '\n'), 0o600); err != nil {
		return errors.Wrapf(ctx, err, "write %s", tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Wrapf(ctx, err, "replace %s", path)
	}
	return nil
}

// Classify returns the verdict for one tracked row.
//
// ⚠️ Every branch reads a field; none infers. An absent or unparseable value
// falls through to runnable — see the package doc on failing toward armed.
func Classify(
	ctx context.Context,
	task sweepgate.Task,
	today time.Time,
	stderr io.Writer,
) RowVerdict {
	status := strings.ToLower(strings.TrimSpace(task.Status))
	if terminalStatuses[status] {
		return RowVerdict{Kind: "terminal"}
	}
	if unsurfacedStatuses[status] {
		return RowVerdict{Kind: "quiet"}
	}
	unapproved := strings.ToLower(strings.TrimSpace(task.Phase)) == unapprovedPhase
	state, _, err := pkg.DeferState(ctx, task.DeferDate, today)
	if err != nil {
		// Fail toward ARMED, as the module has always documented: a defer this
		// check cannot read is not one it can rule the row out on, so the row
		// stays runnable — and the reason is said rather than swallowed.
		if stderr != nil {
			fmt.Fprintf(stderr, "manager-quiet: %s — not counted as a defer\n", err.Error())
		}
		state = pkg.DeferInvalid
	}
	// ⚠️ The deferred read sits ABOVE the unapproved-phase read, and that order is
	// load-bearing: a `phase: todo` row with a future `defer_date` is quiet for TWO
	// reasons, and returning on the phase alone drops the date the stand-down line
	// needs.
	if state == pkg.DeferDeferred {
		return RowVerdict{
			Kind:       "quiet",
			Defer:      pkg.Display(ctx, task.DeferDate),
			Unapproved: unapproved,
		}
	}
	if unapproved {
		return RowVerdict{Kind: "quiet", Unapproved: true}
	}
	if len(task.BlockedByUnmet) > 0 {
		return RowVerdict{Kind: "quiet", Blocked: append([]string{}, task.BlockedByUnmet...)}
	}
	return RowVerdict{Kind: "runnable"}
}

// ResolveExemption resolves the wake-counted marker on this subject's own pages.
//
// Resolved through the TRACKED ROWS' `goals:` rather than from the subject name.
// Intersecting with members keeps the read on the subject's own pages — a row
// cross-listed to an unrelated goal must not lend that goal's marker to a
// subject that does not own it.
//
// ⚠️ An unreadable or absent page is NOT an exemption. The marker is an opt-in
// exception, so its absence is the default.
//
// The page comes from the subject source, never a path join: `pkg/sweepgate`
// opens no vault page outside tests, and a second reader here would be the third
// copy of "where does a subject page live".
func ResolveExemption(
	ctx context.Context,
	subjects sweepgate.SubjectSource,
	vault string,
	members []string,
	tracked []sweepgate.Task,
) Exemption {
	memberSet := make(map[string]bool, len(members))
	for _, member := range members {
		memberSet[member] = true
	}
	named := make(map[string]bool)
	for _, task := range tracked {
		for _, goal := range task.Goals {
			if memberSet[goal] {
				named[goal] = true
			}
		}
	}
	names := make([]string, 0, len(named))
	for name := range named {
		names = append(names, name)
	}
	sort.Strings(names)
	reasons := make([]string, 0)
	pages := make([]string, 0)
	for _, name := range names {
		// ⚠️ `name` comes from a vault-authored `goals:` entry and is joined into a
		// page path. A member carrying `..` or a separator would address a page
		// outside the vault — the same refusal `ResolveSubject` makes.
		if err := sweepgate.RefuseUnsafeSubject(ctx, name); err != nil {
			continue
		}
		reason := exemptionReason(ctx, subjects, vault, name)
		if reason != "" {
			reasons = append(reasons, reason)
			pages = append(pages, name)
		}
	}
	first := ""
	if len(reasons) > 0 {
		first = reasons[0]
	}
	return Exemption{Reason: first, Pages: pages}
}

// exemptionReason reads `quiet_check_exempt` from the member's page, in either
// subject folder. "" when the page is absent, unreadable, or carries no marker.
func exemptionReason(
	ctx context.Context,
	subjects sweepgate.SubjectSource,
	vault, name string,
) string {
	if subjects == nil {
		return ""
	}
	for _, dirname := range subjectDirnames {
		doc, found, err := subjects.Page(ctx, vault, dirname+"/"+name+".md")
		if err != nil || !found {
			continue
		}
		value, ok := doc.Frontmatter[ExemptKey]
		if !ok {
			continue
		}
		reason := strings.Trim(strings.TrimSpace(fmt.Sprintf("%v", value)), `'"`)
		if reason != "" {
			return reason
		}
	}
	return ""
}

// Survey classifies every tracked row of one subject.
//
// The task set is sweepgate.ResolveTracked — a member may be a goal (admits tasks
// whose `goals:` name it) or a task named directly — so this check and the sweep
// see the same rows, through the same source.
func Survey(
	ctx context.Context,
	subjects sweepgate.SubjectSource,
	tasks sweepgate.TaskSource,
	vault string,
	members []string,
	today time.Time,
	stderr io.Writer,
) (Seen, error) {
	tracked, err := sweepgate.ResolveTracked(ctx, tasks, vault, members)
	if err != nil {
		return Seen{}, err
	}
	statuses, err := sweepgate.BlockerStatuses(ctx, tasks, vault)
	if err != nil {
		return Seen{}, err
	}
	sweepgate.ApplyBlockedUpstream(tracked, statuses)
	out := Seen{
		Runnable:   make([]string, 0),
		Quiet:      make([]string, 0),
		Terminal:   make([]string, 0),
		Defer:      make(map[string]string),
		Blocked:    make(map[string][]string),
		Unapproved: make([]string, 0),
		Exempt:     ResolveExemption(ctx, subjects, vault, members, tracked),
	}
	for _, task := range tracked {
		verdict := Classify(ctx, task, today, stderr)
		switch verdict.Kind {
		case "terminal":
			out.Terminal = append(out.Terminal, task.Name)
		case "quiet":
			out.Quiet = append(out.Quiet, task.Name)
		default:
			out.Runnable = append(out.Runnable, task.Name)
		}
		if verdict.Defer != "" {
			out.Defer[task.Name] = verdict.Defer
		}
		if len(verdict.Blocked) > 0 {
			out.Blocked[task.Name] = verdict.Blocked
		}
		if verdict.Unapproved {
			out.Unapproved = append(out.Unapproved, task.Name)
		}
	}
	return out, nil
}

// ReopenTrigger names what would make this subject live again.
//
// The EARLIEST future `defer_date` when any quiet row carries one, because that
// is the first date the subject can change on its own; otherwise the blocking
// task names; otherwise an explicit "no named trigger".
//
// ⚠️ The no-trigger case says so in words rather than returning "": an empty tail
// would satisfy a literal probe while naming nothing, and a reader cannot tell
// "no trigger exists" from "the trigger failed to compute".
func ReopenTrigger(ctx context.Context, seen Seen) string {
	dates := make([]string, 0, len(seen.Defer))
	for _, value := range seen.Defer {
		if value != "" {
			dates = append(dates, value)
		}
	}
	// Sorted by the INSTANT, not by the rendered string: two rows in different
	// UTC offsets sort by their digits otherwise, naming the wrong "earliest".
	sort.SliceStable(dates, func(i, j int) bool {
		left, _, _ := pkg.ParseDeferDate(ctx, dates[i])
		right, _, _ := pkg.ParseDeferDate(ctx, dates[j])
		return left.Before(right)
	})
	if len(dates) > 0 {
		return dates[0]
	}
	if len(seen.Blocked) > 0 {
		// The BLOCKERS, never the blocked rows: the subject reopens when a
		// blocker completes, so naming the row that is waiting would name the
		// wrong end of the edge.
		unique := make(map[string]bool)
		for _, blockers := range seen.Blocked {
			for _, blocker := range blockers {
				unique[blocker] = true
			}
		}
		names := make([]string, 0, len(unique))
		for name := range unique {
			names = append(names, name)
		}
		sort.Strings(names)
		return "blocked by " + strings.Join(names, ", ")
	}
	return "no named trigger"
}

// VerdictFor answers `armed` | `sleep-until` | `self-close` | `stood-down`.
//
// ⚠️ A date-gated subject SLEEPS; it does not stand down. When every quiet row is
// quiet BECAUSE it carries a future `defer_date`, the subject is not finished and
// not blocked — it is waiting on a date it already knows, and standing it down
// puts a human in the loop every morning to re-arm it.
//
// The test is set equality, not a count: a subject with even one row quiet for
// another reason — backlog, hold, `phase: todo`, or an unmet `blocked_by` — fails
// it and still stands down.
//
// ⚠️ Unapproved is the explicit form of the `phase: todo` half: such a row now
// ALSO carries its `defer_date` into Defer, so without this check the date alone
// would flip an unapproved row into `sleep-until` — sleeping past an approval
// nobody has given.
//
// ⚠️ Exempt turns the date-gated branch into `armed`, and ONLY that branch. It
// blocks `sleep-until`, never `stood-down`: a sleep is "every quiet row waits on
// a clock", a stand-down is "no row advances without a human", where no wake
// helps.
func VerdictFor(seen Seen, count int) string {
	if count < QuietTicksToStandDown {
		return VerdictArmed
	}
	// The runnable guard is not redundant: a runnable row resets count to 0
	// before this is called, but this package's whole invariant is failing toward
	// ARMED, and a future change to the counter must not be able to turn a subject
	// with live work into a sleeping one.
	if len(seen.Runnable) > 0 {
		return VerdictArmed
	}
	if len(seen.Quiet) > 0 &&
		sameSet(seen.Quiet, keysOf(seen.Defer)) &&
		len(seen.Unapproved) == 0 {
		if seen.Exempt.Reason != "" {
			return VerdictArmed
		}
		return VerdictSleepUntil
	}
	// Every tracked task is TERMINAL and no worker of this session is live: the
	// manager has nothing left to drive and no worker to answer for, so it closes
	// ITSELF rather than standing down and lingering. A live worker keeps the loop
	// ARMED (wait for it); an unreadable count keeps it ARMED too.
	if len(seen.Runnable) == 0 && len(seen.Quiet) == 0 && len(seen.Terminal) > 0 {
		if seen.LiveWorkers == nil {
			// Cannot confirm the worker count: keep the existing STAND-DOWN (a
			// marker, the session stays alive), never a close — a close on an
			// unconfirmed count is the one direction that orphans.
			return VerdictStoodDown
		}
		if *seen.LiveWorkers > 0 {
			return VerdictArmed
		}
		return VerdictSelfClose
	}
	return VerdictStoodDown
}

func sameSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	leftSet := make(map[string]bool, len(left))
	for _, value := range left {
		leftSet[value] = true
	}
	for _, value := range right {
		if !leftSet[value] {
			return false
		}
	}
	return true
}

func keysOf(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	return out
}

// Tick records one tick and returns the verdict. This is the whole rule.
//
// A runnable task resets the counter to 0 — the reset is what makes the count
// CONSECUTIVE, and a counter that only ever incremented would stand a subject
// down two ticks after its last quiet one, however much work arrived in between.
//
// ⚠️ Record=false answers the same question WITHOUT writing, reporting the STORED
// count. A caller that is only reading must not advance the stand-down counter:
// every wake tick would otherwise be an extra quiet tick for every subject it
// looked at, and enough of them would stand a live manager down.
func Tick(ctx context.Context, opts Options) (Result, error) {
	// `ResolveSubject` refuses on both-match and no-match — never a silent
	// preference. A refusal here must not touch the counter, so it is caught
	// before any write.
	branch, members, err := sweepgate.ResolveSubject(
		ctx, opts.Subjects, opts.Vault, opts.Subject,
	)
	if err != nil {
		return Result{}, err
	}
	slug, err := sweepgate.Slug(ctx, opts.Subject)
	if err != nil {
		return Result{}, err
	}
	stateDir := ResolveStateDir(opts.StateDir)
	seen, err := Survey(
		ctx, opts.Subjects, opts.Tasks, opts.Vault, members, opts.Today, opts.Stderr,
	)
	if err != nil {
		return Result{}, err
	}
	seen.LiveWorkers = liveWorkerCount(ctx, opts)
	prior, priorTick := ReadQuietState(slug, stateDir)
	key, hasKey := TickKey(branch, slug, stateDir)
	var count int
	switch {
	case len(seen.Runnable) > 0:
		count = 0
	case hasKey && priorTick != noTick && key == priorTick:
		// A SECOND read of the SAME tick. The count already reflects this tick,
		// so this read is INERT — never an extra tick.
		count = prior
	default:
		count = prior + 1
	}
	if opts.Record {
		written := int64(0)
		if hasKey {
			written = key
		} else if priorTick != noTick {
			written = priorTick
		}
		if err := WriteQuietState(ctx, slug, count, written, stateDir); err != nil {
			return Result{}, err
		}
	} else {
		// A read-only caller reports the STORED count and writes nothing.
		count = prior
	}
	return Result{
		Subject:          opts.Subject,
		Slug:             slug,
		Runnable:         seen.Runnable,
		Quiet:            seen.Quiet,
		Terminal:         seen.Terminal,
		ConsecutiveQuiet: count,
		Verdict:          VerdictFor(seen, count),
		Trigger:          ReopenTrigger(ctx, seen),
		Exempt:           seen.Exempt,
	}, nil
}

// liveWorkerCount takes this session's live-worker count, or nil when it could
// not be taken.
func liveWorkerCount(ctx context.Context, opts Options) *int {
	if opts.LiveWorkers == nil {
		return nil
	}
	sessionID := strings.TrimSpace(opts.SessionID)
	if sessionID == "" {
		return nil
	}
	count, ok := opts.LiveWorkers(ctx, sessionID)
	if !ok {
		return nil
	}
	return &count
}

// SessionIDFromEnv reads this session's own id the way the Python did.
func SessionIDFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("CLAUDE_SESSION_ID"))
}
