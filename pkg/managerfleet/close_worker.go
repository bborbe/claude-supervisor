// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/stuckidle"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// liveWindow is `who-needs-me.py`'s LIVE_WINDOW: a transcript written inside it
// means the session is live even though the registry does not list it.
//
// The seconds-to-Duration conversion is load-bearing — `roundreadings.LiveWindow`
// is the bare number 300, and comparing a Duration to it directly would compare
// against 300 NANOSECONDS.
const liveWindow = time.Duration(roundreadings.LiveWindow) * time.Second

// Refusal tokens. The string IS the contract: it is the first line of stdout and
// the thing every caller branches on.
const (
	TokenUnknownSessionID = "unknown-session-id"
	TokenAmbiguousPID     = "ambiguous-pid"
	TokenHeldSession      = "held-session"
	TokenNotSelf          = "not-self"
	TokenBusyTarget       = "busy-target"
	TokenDirtyWorktree    = "dirty-worktree"
	TokenGateHeld         = "gate-held"
	TokenGateUnanswerable = "gate-unanswerable"
	TokenTaskUnresolved   = "task-unresolved"
	TokenTaskNotTerminal  = "task-not-terminal"
	TokenGateUncarded     = "gate-uncarded"
	TokenUnanchoredClosed = "unanchored-closed"
	TokenLiveWorkers      = "live-workers"
	TokenLivenessUnknown  = "liveness-unknown"
	TokenUnregisteredLive = "unregistered-live"
	// TokenNotWired is a WIRING failure, not a verdict about a session: the caller
	// passed no anchor or liveness reader, so the guards that depend on them would
	// silently not run.
	TokenNotWired = "not-wired"
	// TokenPaneCloseUnported means the target is pane-backed and the pane join is
	// not ported, so no close was attempted.
	TokenPaneCloseUnported = "pane-close-unported"
	// TokenCloseFailed means the signal was sent and the pid survived it.
	TokenCloseFailed = "close-failed"
)

// LiveTaskRefusals is `LIVE_TASK_REFUSALS`: the refusals that mean "the task is
// alive, this session's work is not finished".
//
// One definition, every consumer: a new live-task refusal goes here, and no
// consumer compares against a literal. Adding a token without widening the
// consumers would silently reclassify a gated row as `task-unresolved`.
var LiveTaskRefusals = map[string]bool{
	TokenTaskNotTerminal: true,
	TokenGateUncarded:    true,
}

// PaneResolver resolves a session's pid to the pane it runs in.
//
// Narrower than the fleet's Pane interface on purpose: the close path resolves and
// kills, and has no business reading a screen or typing into one.
type PaneResolver interface {
	PaneFor(ctx context.Context, pid int) (paneID string, err error)
}

// LiveWorkerLister reports the live workers a manager spawned.
//
// Structurally identical to `managerliveness.LiveWorkerLister`, declared here so
// this package does not import that one and so any adapter satisfying the shape
// can be passed. `known` false is "could not count", never "none live".
type LiveWorkerLister interface {
	LiveWorkers(ctx context.Context, managerSessionID string) (workers []string, known bool)
}

// AnchorReader answers the two facts the task guards need.
//
// They are SEPARATE because they are different questions: "does any page carry
// this session" decides `unanchored-closed`, while "is that page non-terminal"
// decides `task-not-terminal`. A completed task is anchored AND terminal — it
// permits the close — so a reader that only reported non-terminal pages would
// report every finished session as unanchored.
type AnchorReader interface {
	// Sessions returns every session id a page carries, whatever its status, and
	// whether the search was complete. Incomplete is the unproven case.
	Sessions(ctx context.Context) (carried map[string]bool, complete bool)
	// Open reports whether that session's page is non-terminal.
	Open(ctx context.Context, sessionID string) bool
	// GateUncarded reports whether that session's page declares a
	// production-touching or operator gate with NO attention card recorded.
	//
	// It is `uncarded_gate()`: a worker that stopped at a gate and posted no card
	// left a row that looks finished and is not. The refusal names the card, so a
	// worker reading it posts one rather than finishing or deferring work it
	// deliberately stopped.
	GateUncarded(ctx context.Context, sessionID string) bool
}

// CloseDeps is what one close invocation reads. Every directory is explicit so a
// test can point at a fabricated tree rather than the live fleet.
type CloseDeps struct {
	// RegistryDir is the session registry.
	RegistryDir string
	// HoldStore is the operator's session-holds JSON.
	HoldStore string
	// ProjectsDir holds the session transcripts.
	ProjectsDir string
	// Store reads the attention store.
	Store StoreGetter
	// Anchor reports the session ids carrying a non-terminal page. Nil skips the
	// task guards — a caller that has not wired it must not be told a session is
	// unanchored on no evidence.
	Anchor AnchorReader
	// NewAnchor builds a fresh Anchor for one close. The anchor reads the page index
	// once and keeps it, so a process that closes sessions for days must not reuse
	// one: it would judge every page by its status at the first close. Nil keeps
	// Anchor.
	NewAnchor func() AnchorReader
	// Lister counts the session's live spawned workers. Nil skips the liveness
	// guards, for the same reason.
	Lister LiveWorkerLister
	// Pane resolves a session's pid to the pane it runs in. Nil refuses a
	// pane-backed close rather than reporting one that did not happen.
	Pane PaneResolver
	// Marker runs the stop path for a closed MANAGER (records the `.reset` epoch;
	// no `.stopped` marker is written). Nil skips it — and skipping is only honest
	// where nothing will read it, because a manager closed without the stop record
	// is later indistinguishable from one that crashed.
	Marker StanddownMarker
	// RunningClearer clears the closed manager's subject page `running` field —
	// the stop signal (no `.stopped` marker). Nil skips the page write; the stop
	// record still stands.
	RunningClearer RunningClearer
	// WorkerManagerDir holds the per-session manager registrations the marker is
	// keyed from. Empty means no registration can be read, so no marker is written.
	WorkerManagerDir string
	// SelfSessionID is the caller's own session id, from its environment.
	SelfSessionID string
	// Now is the clock, injected so a test never races the wall.
	Now time.Time
	// OperatorStop marks the close as the operator's Stop click, the ONE close that
	// runs on a non-terminal row.
	//
	// Stop ends a live session while its page stays live: a flagged row is reopened
	// by the next tick, an unflagged one stays closed. Every row a user would Stop
	// is `in_progress`, so the task gate — which keeps a manager from closing a
	// parked worker — would refuse every Stop. It stays on every other close, where
	// a close is a claim that the work is finished.
	OperatorStop bool
}

// StanddownMarker runs the stop path for one manager.
type StanddownMarker interface {
	// WriteStanddown runs the stop path (records the reset epoch) and returns its slug.
	WriteStanddown(ctx context.Context, subject, branch string) (string, error)
}

// CloseVerdict is one invocation's answer.
type CloseVerdict struct {
	// Token is the first stdout line when it is a refusal token. Empty when the
	// invocation reached the close outcome, whose first line is the header.
	Token string
	// Detail is the sentence after the token.
	Detail string
	// Lines is the full stdout the invocation produces, in order. For a refusal
	// it is the token then the sentence; for a close outcome it is the header,
	// then `self-close` when the caller was closing itself.
	Lines []string
	// ExitCode is 0 closed, 1 refusal/error, 2 usage.
	ExitCode int
}

// RunClose is the close path's guard sequence, then the close itself.
//
// The guards run in `close-worker.py`'s order — registry resolve, held, not-self,
// busy, worktree, classify, live workers, task — and a session that passes every
// one is closed (pane kill, or SIGTERM on the registry pid). The task guards are
// the single exception, and only for the operator's Stop: see CloseDeps.OperatorStop.
//
// The ORDER is the contract: a held session refuses before busy, and busy refuses
// before the worktree, because each later guard assumes the earlier ones passed.
func RunClose(
	ctx context.Context,
	deps CloseDeps,
	sessionID string,
	dryRun, self bool,
) CloseVerdict {
	// A missing seam is a WIRING failure and must refuse, never skip. Skipping
	// would run the close with its task and liveness guards disabled — a close
	// that looks guarded and is not, which is the worst failure this path can have.
	if deps.Anchor == nil || deps.Lister == nil {
		return CloseVerdict{Token: TokenNotWired,
			Detail:   "the close path needs an anchor and a liveness reader; refusing rather than running with those guards disabled",
			ExitCode: 1}
	}
	entries, err := pkg.NewSessionRegistry(deps.RegistryDir).Entries(ctx)
	if err != nil {
		return CloseVerdict{Token: TokenUnknownSessionID,
			Detail: fmt.Sprintf("the registry at %s could not be read", deps.RegistryDir), ExitCode: 1}
	}

	entry, refusal := pkg.ResolveRestartTarget(sessionID, entries)
	switch refusal {
	case pkg.RestartRefusalUnknownSessionID:
		// A live session with NO registry entry is unaddressable, not unknown: its
		// transcript proves it is running while the registry cannot name a pid to
		// close. Reporting `unknown-session-id` there would tell a caller the id is
		// wrong when it is merely unregistered.
		now := deps.Now
		if now.IsZero() {
			now = time.Now()
		}
		if age, ok := TranscriptAge(now, sessionID, deps.ProjectsDir); ok && age <= liveWindow {
			return CloseVerdict{Token: TokenUnregisteredLive,
				Detail: fmt.Sprintf("no registry entry carries session id %s, but its transcript was written %s ago — a live session this verb cannot close",
					sessionID, age.Truncate(time.Second)),
				ExitCode: 1}
		}
		return CloseVerdict{Token: TokenUnknownSessionID,
			Detail: fmt.Sprintf("no registry entry carries session id %s", sessionID), ExitCode: 1}
	case pkg.RestartRefusalAmbiguousPID:
		return CloseVerdict{Token: TokenAmbiguousPID,
			Detail: fmt.Sprintf("registry entries claim session %s and none owns it", sessionID), ExitCode: 1}
	}

	// Held outranks every other consideration: busy says the moment is wrong, a
	// hold says the session is not yours to touch at all.
	if reason, held := heldReason(deps.HoldStore, sessionID); held {
		return CloseVerdict{Token: TokenHeldSession,
			Detail: fmt.Sprintf("session %s carries an operator hold (%s); only the operator releases it",
				sessionID, reason), ExitCode: 1}
	}

	selfClose := false
	if self {
		if deps.SelfSessionID == "" || deps.SelfSessionID != sessionID {
			return CloseVerdict{Token: TokenNotSelf,
				Detail: fmt.Sprintf("--self target %s is not this session's own registry id (%s)",
					sessionID, orUnresolved(deps.SelfSessionID)), ExitCode: 1}
		}
		selfClose = true
	}

	if status := strings.ToLower(strings.TrimSpace(entry.Status)); status != "idle" && !selfClose {
		return CloseVerdict{Token: TokenBusyTarget,
			Detail: fmt.Sprintf("session %s is %s, not idle; a close loses the in-flight work",
				sessionID, orUnknown(status)), ExitCode: 1}
	}

	verdict, tracked, _ := WorktreeProbe(ctx, entry.Cwd)
	if verdict == WorktreeDirty && OtherOccupants(toOccupantMap(entries), entry.Cwd, sessionID) == 0 {
		return CloseVerdict{Token: TokenDirtyWorktree,
			Detail: fmt.Sprintf("session %s is the only live session in %s and that worktree has %d tracked change(s)",
				sessionID, entry.Cwd, len(tracked)), ExitCode: 1}
	}

	transcriptPath := resolveTranscriptPath(deps.ProjectsDir, sessionID)
	branch, closer := Classify(transcriptPath, entry.Entrypoint, sessionID, deps.Store)
	switch branch {
	case CloseGateHeld:
		if exitHandoverIsMoot(ctx, deps, entry.PID, closer) {
			break
		}
		return CloseVerdict{Token: TokenGateHeld,
			Detail: fmt.Sprintf("session %s holds an unanswered operator gate (%s)", sessionID, closer), ExitCode: 1}
	case CloseGateUnanswerable:
		return CloseVerdict{Token: TokenGateUnanswerable,
			Detail: fmt.Sprintf("session %s holds a gate no channel can release (%s)", sessionID, closer), ExitCode: 1}
	}

	// A manager must not close while it still has live workers: a headless
	// worker's permission prompts park with the session that spawned it, and only
	// that session can release them. Closing it leaves the worker with no answer
	// path and its gates time out.
	if deps.Lister != nil {
		children, known := deps.Lister.LiveWorkers(ctx, sessionID)
		if !known {
			// An unreadable ledger is not an empty one — refusing is the only
			// honest answer to "I could not count".
			return CloseVerdict{Token: TokenLivenessUnknown,
				Detail:   fmt.Sprintf("%s's live workers could not be counted; refusing to close a session that may still be a manager on no evidence", sessionID),
				ExitCode: 1}
		}
		if len(children) > 0 {
			return CloseVerdict{Token: TokenLiveWorkers,
				Detail: fmt.Sprintf("session %s still has %d live worker(s); closing it would leave them without an answer path",
					sessionID, len(children)),
				ExitCode: 1}
		}
	}

	// Task guards. The anchor reader filters terminal statuses out, so a hit means
	// this session's task is still open; an ERROR means the search proved nothing,
	// which is not the same as "nothing anchors it".
	//
	// ⚠️ The operator's Stop is the ONE close that skips them (deps.OperatorStop).
	// Stop exists to end a live session while its row stays live — a flagged row is
	// reopened by the next tick, an unflagged one stays closed — so a non-terminal
	// status is what a Stop expects, not a reason to refuse. The gate stays on every
	// other close (the park, `/supervisor:close`, the flagged tick's auto-close),
	// where a close is a claim that the work is finished.
	unanchored := false
	if deps.Anchor != nil && !deps.OperatorStop {
		verdict, unanchoredSession := taskGuards(ctx, deps, sessionID)
		if verdict != nil {
			return *verdict
		}
		unanchored = unanchoredSession
	}

	// The checks above take several reads, and a turn may have started meanwhile.
	if !dryRun && !selfClose {
		if status := currentStatus(ctx, deps.RegistryDir, sessionID); status != "idle" {
			return CloseVerdict{Token: TokenBusyTarget,
				Detail:   fmt.Sprintf("session %s became %s while the close was checked", sessionID, orUnknown(status)),
				ExitCode: 1}
		}
	}

	// ⚠️ A `--self` close kills THIS process, so its marker must be written BEFORE
	// the signal — nothing after it runs. It goes here, after every guard has passed,
	// so a refusal returns before a false stand-down is recorded.
	var markerLines []string
	if !dryRun && selfClose {
		markerLines = deliberateEndMarker(ctx, deps, sessionID)
	}

	// A pane-backed session is closed through its pane; a detached dtach-wrapped
	// session has no pane, so it is closed through its dtach socket instead.
	if !dryRun && entry.Entrypoint != headlessEntrypoint {
		if deps.Pane == nil {
			return CloseVerdict{Token: TokenPaneCloseUnported,
				Detail:   fmt.Sprintf("session %s is pane-backed (entrypoint %q) and no pane resolver is wired; nothing was closed", sessionID, entry.Entrypoint),
				ExitCode: 1}
		}
		paneID, paneErr := deps.Pane.PaneFor(ctx, entry.PID)
		if paneErr != nil || paneID == "" {
			closed, dtachErr := closeDtachSession(ctx, entry.PID)
			if dtachErr != nil {
				return CloseVerdict{Token: TokenCloseFailed,
					Detail:   dtachErr.Error(),
					ExitCode: 1}
			}
			if !closed {
				return CloseVerdict{Token: TokenPaneCloseUnported,
					Detail:   fmt.Sprintf("session %s is pane-backed but its pane could not be resolved; nothing was closed", sessionID),
					ExitCode: 1}
			}
		} else if err := KillPane(ctx, paneID); err != nil {
			// `kill-pane` refuses a DEAD pane, so an error here is a report, not a
			// silent no-op.
			return CloseVerdict{Token: TokenCloseFailed,
				Detail:   err.Error(),
				ExitCode: 1}
		}
	}

	// A headless session is closed by signalling its registry pid.
	if !dryRun {
		if !TerminateSession(ctx, entry.PID) {
			return CloseVerdict{Token: TokenCloseFailed,
				Detail:   fmt.Sprintf("session %s (pid %d) survived SIGTERM; it is still running", sessionID, entry.PID),
				ExitCode: 1}
		}
	}

	// A foreign-target close writes its marker only once the close has LANDED, so a
	// failed close never reads as a deliberate end — no marker means "no deliberate
	// end recorded", which keeps the crashed case recoverable.
	if !dryRun && !selfClose {
		markerLines = deliberateEndMarker(ctx, deps, sessionID)
	}

	header := fmt.Sprintf("🧹 close-worker · session %s · pid %d · '%s'", sessionID, entry.PID, entry.Name)
	var lines []string
	if unanchored {
		// The token precedes the header, so the caller's machine-parsed first line
		// is the outcome, not the human line.
		lines = append(lines, TokenUnanchoredClosed)
	}
	lines = append(lines, header)
	// `self-close` prints AFTER the header — measured by running both shapes; the
	// token set is what separates this outcome from a plain close.
	if selfClose {
		lines = append(lines, "self-close")
	}
	lines = append(lines, markerLines...)
	return CloseVerdict{Lines: lines, ExitCode: 0}
}

// taskGuards applies the anchor reader's answers to one close.
//
// A nil verdict lets the close go on. unanchored reports a COMPLETE search that
// found no page carrying the session — the success line names that, because
// "nothing claims this session" is a different fact from "its page is terminal".
//
// It is the whole task gate, and the caller runs it for every close except the
// operator's Stop: see CloseDeps.OperatorStop.
func taskGuards(
	ctx context.Context, deps CloseDeps, sessionID string,
) (verdict *CloseVerdict, unanchored bool) {
	carried, complete := deps.Anchor.Sessions(ctx)
	if !complete {
		// Absent evidence is not evidence of a finished task — fail closed.
		return &CloseVerdict{Token: TokenTaskUnresolved,
			Detail:   fmt.Sprintf("no page could be searched for session %s; absence is unproven", sessionID),
			ExitCode: 1}, false
	}
	if !carried[sessionID] {
		return nil, true
	}
	if !deps.Anchor.Open(ctx, sessionID) {
		return nil, false
	}
	// The more specific refusal wins over the generic one: a task parked on an
	// operator gate needs a CARD, not a terminal status.
	if deps.Anchor.GateUncarded(ctx, sessionID) {
		return &CloseVerdict{Token: TokenGateUncarded,
			Detail:   fmt.Sprintf("session %s sits on a production-touching gate with no attention card recorded; a close needs a card id or a future defer_date", sessionID),
			ExitCode: 1}, false
	}
	return &CloseVerdict{Token: TokenTaskNotTerminal,
		Detail:   fmt.Sprintf("session %s still holds a non-terminal task; a close needs a terminal status", sessionID),
		ExitCode: 1}, false
}

// deliberateEndMarker is `write_deliberate_end_marker()`: the stop path for a
// session that has a manager REGISTRATION, and nothing for a worker. It records the
// `.reset` epoch the next arm consumes; no `.stopped` marker is written.
//
// A worker owns no loop to stand down, so a fabricated stop record would suppress a
// legitimate restart of the task it was working. A failed lookup or an unreadable
// registration writes nothing for the same reason — no record is "no deliberate end
// recorded", which keeps the crashed case recoverable.
//
// The registration is the source the manager tier itself resolved at arm time, so
// the record is keyed exactly as the resolver reads it, never re-derived from a page
// name.
func deliberateEndMarker(ctx context.Context, deps CloseDeps, sessionID string) []string {
	if deps.Marker == nil || strings.TrimSpace(deps.WorkerManagerDir) == "" {
		return nil
	}
	record, found, err := sweepgate.ReadRegistration(ctx, deps.WorkerManagerDir, sessionID)
	if err != nil || !found || record.Subject == "" || record.Branch == "" {
		return nil
	}
	slug, err := deps.Marker.WriteStanddown(ctx, record.Subject, record.Branch)
	if err != nil {
		// The close already happened; a stop-record failure is REPORTED and never undoes it.
		return []string{fmt.Sprintf("   ⚠️ stop reset epoch not recorded for %q (%s): %v",
			record.Subject, record.Branch, err)}
	}
	lines := []string{"   🛑 stop reset epoch: " + slug}
	if deps.RunningClearer != nil && record.Branch != "fleet" {
		// Fold the registration's vault the way every sweepgate reader does: it may
		// spell a path, a retired name or a display-case name, while vault-cli's
		// `--vault` wants the registered NAME.
		vault := sweepgate.VaultName(record.Vault)
		if vault == "(none)" {
			vault = ""
		}
		if vault == "" {
			lines = append(lines, fmt.Sprintf(
				"   ⚠️ running not cleared for %q (%s): registration names no vault",
				record.Subject, record.Branch))
		} else if err := deps.RunningClearer.ClearRunning(
			ctx, record.Branch, vault, record.Subject,
		); err != nil {
			lines = append(lines, fmt.Sprintf(
				"   ⚠️ running not cleared for %q (%s): %v",
				record.Subject, record.Branch, err))
		}
	}
	return lines
}

// withFreshAnchor returns the deps with a page reader built for this close.
func (d CloseDeps) withFreshAnchor() CloseDeps {
	if d.NewAnchor != nil {
		d.Anchor = d.NewAnchor()
	}
	return d
}

// inProcessCloser runs the Go close path in-process.
type inProcessCloser struct {
	deps CloseDeps
}

// NewInProcessCloser is the Go replacement for NewScriptCloser: the same
// SessionCloser contract, run in-process instead of shelling out to
// close-worker.py.
//
// The refusal is the verdict's token and sentence, which is what the script
// closer returned too — so a caller cannot tell the two apart by their contract,
// only by their speed and by the absence of a Python process.
func NewInProcessCloser(deps CloseDeps) SessionCloser {
	return &inProcessCloser{deps: deps}
}

// NewInProcessStopCloser is NewInProcessCloser for the operator's Stop click: the
// same guard sequence minus the task gate.
//
// It is a separate constructor rather than a per-call argument because the
// policy belongs to the caller, not to the session: the daemon wires this one
// into `Stopper`'s Stop path and the plain one everywhere else (the park,
// `/supervisor:close`, the flagged tick's auto-close). A stop ends a live session
// on a page that stays live, so a non-terminal status is what it expects.
func NewInProcessStopCloser(deps CloseDeps) SessionCloser {
	deps.OperatorStop = true
	return &inProcessCloser{deps: deps}
}

// Close runs the guard sequence and reports the refusal, if any.
func (c *inProcessCloser) Close(ctx context.Context, sessionID string) (string, string, error) {
	verdict := RunClose(ctx, c.deps.withFreshAnchor(), sessionID, false, false)
	if verdict.ExitCode == 0 {
		return "", "", nil
	}
	return verdict.Token, verdict.Detail, nil
}

// exitHandover matches the head of a closer that asks the operator to type `/exit`:
// `you run: /exit`, with an optional trailing period and an optional tail.
var exitHandover = regexp.MustCompile("(?i)^you run\\s*[:—–-]*\\s*`?/exit`?\\s*[.!]?\\s*(.*)$")

// exitHandoverReason is the only tail a `/exit` closer may carry: a dash and one
// explanatory clause that starts like a statement ("the pane cannot close itself").
// It may not cross a sentence boundary, semicolon, question or exclamation mark.
var exitHandoverReason = regexp.MustCompile(
	"(?i)^[—–-]\\s*(?:the|this|that|because|since|it|its|there|no|nobody|nothing)\\b[^`/?.;!]*$",
)

// exitHandoverSecondAction catches a clause that continues with another request —
// a question or a second instruction — which is a different closer and keeps the
// gate held.
var exitHandoverSecondAction = regexp.MustCompile(
	`(?i)\b(then|and|or|also|should|please|after|before|first|next|run|restart|execute|deploy|reboot|kill|delete|send|call|wait|make)\b`,
)

// exitHandoverOnly matches a closer that asks for nothing but `/exit`.
func exitHandoverOnly(closer string) bool {
	match := exitHandover.FindStringSubmatch(strings.TrimSpace(closer))
	if match == nil {
		return false
	}
	tail := strings.TrimSpace(match[1])
	if tail == "" {
		return true
	}
	return exitHandoverReason.MatchString(tail) && !exitHandoverSecondAction.MatchString(tail)
}

// exitHandoverIsMoot reports a gate nobody can release: the closer asks for `/exit`
// and the session has no pane to type it into. Holding the close on it would keep
// the session alive for a request this close fulfils.
func exitHandoverIsMoot(ctx context.Context, deps CloseDeps, pid int, closer string) bool {
	if deps.Pane == nil || !exitHandoverOnly(closer) {
		return false
	}
	paneID, err := deps.Pane.PaneFor(ctx, pid)
	return err == nil && paneID == ""
}

// closeDtachSession closes a dtach-wrapped session that has no pane (a detached
// session) through its dtach socket: SIGTERM the claude process under the dtach
// server and wait for the socket to disappear. Returns closed=true when a dtach
// session was found and closed, and an error when the close failed.
func closeDtachSession(ctx context.Context, pid int) (bool, error) {
	socket, err := pkg.DtachSocketForPID(ctx, pid)
	if err != nil {
		return false, errors.Wrap(ctx, err, "resolve dtach socket failed")
	}
	if socket == "" {
		return false, nil
	}
	if err := pkg.DtachKill(ctx, socket); err != nil {
		return true, err
	}
	return true, nil
}

// heldReason is `held_reason()`: the hold's reason, and whether one exists.
//
// A missing or corrupt store reads as "nothing held" — the safe direction here,
// because inventing a hold would refuse a close the operator asked for.
func heldReason(store, sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	if store == "" {
		// Resolve per call rather than snapshotting at construction: the daemon builds
		// CloseDeps once at startup, and a hold written to the moved store after that
		// (or a legacy hold released after the moved store appears) must be seen.
		store = holdStorePath()
	}
	if store == "" {
		return "", false
	}
	raw, err := os.ReadFile(store) //nolint:gosec // the operator's own hold store
	if err != nil {
		return "", false
	}
	var doc struct {
		Holds map[string]map[string]any `json:"holds"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "", false
	}
	entry, ok := doc.Holds[sessionID]
	if !ok {
		return "", false
	}
	if reason, isStr := entry["reason"].(string); isStr && reason != "" {
		return reason, true
	}
	return "held", true
}

// currentStatus reads a session's registry status again, "" when it cannot be read.
func currentStatus(ctx context.Context, registryDir, sessionID string) string {
	entries, err := pkg.NewSessionRegistry(registryDir).Entries(ctx)
	if err != nil {
		return ""
	}
	entry, refusal := pkg.ResolveRestartTarget(sessionID, entries)
	if refusal != "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(entry.Status))
}

// resolveTranscriptPath finds the session's live transcript, or "" when absent. A
// resumed session has one per directory it ran in; the live one is the newest.
func resolveTranscriptPath(projectsDir, sessionID string) string {
	if projectsDir == "" || sessionID == "" {
		return ""
	}
	return stuckidle.ResolveTranscript(sessionID, projectsDir)
}

// toOccupantMap adapts the registry slice to OtherOccupants' map shape.
func toOccupantMap(entries []pkg.RegistryEntry) map[string]sessionidentity.Entry {
	out := make(map[string]sessionidentity.Entry, len(entries))
	for _, entry := range entries {
		out[entry.SessionID] = sessionidentity.Entry{CWD: entry.Cwd, PID: entry.PID}
	}
	return out
}

func orUnresolved(value string) string {
	if value == "" {
		return "unresolved"
	}
	return value
}

func orUnknown(value string) string {
	if value == "" {
		return "in an unknown state"
	}
	return value
}
