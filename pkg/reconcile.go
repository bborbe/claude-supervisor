// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// RowActual is the actual state of one row's session, as the reconcile
// decision compares it against the page's wanted state.
//
// It is the same three-state vocabulary the tick's liveness verdict carries:
// live, proven absent, or unanswerable. Unknown is not absent — a row whose
// session could not be measured is never opened and never closed.
type RowActual string

const (
	// RowActualLive means a session is live on this row.
	RowActualLive RowActual = "live"
	// RowActualAbsent means no session is live on this row, proven.
	RowActualAbsent RowActual = "absent"
	// RowActualUnknown means the actual state could not be measured.
	RowActualUnknown RowActual = "unknown"
)

// RowMode is the mode a live session is actually running in, as the reconcile
// decision compares it against the page's wanted `mode` — the same two-value
// vocabulary as the page (`headless`, `interactive`), plus unknown when the
// live session's mode could not be measured.
type RowMode string

const (
	// RowModeHeadless is a headless child: no pane.
	RowModeHeadless RowMode = "headless"
	// RowModeInteractive is an interactive tab session.
	RowModeInteractive RowMode = "interactive"
	// RowModeUnknown means the live session's mode could not be measured.
	RowModeUnknown RowMode = "unknown"
)

// ReconcileAction is what one row's wanted state asks the fleet to do.
type ReconcileAction string

const (
	// ReconcileOpen means the page wants a session and none is live: open or
	// resume one.
	ReconcileOpen ReconcileAction = "open"
	// ReconcileClose means the page says the row should stop (or is held or
	// deferred) and a session is live: close it through the close guards.
	ReconcileClose ReconcileAction = "close"
	// ReconcileSwitch means the page wants a live session and its `mode` differs
	// from the live session's actual mode: switch it through the restart
	// primitive, keeping the session id.
	ReconcileSwitch ReconcileAction = "switch"
	// ReconcileNoop means wanted and actual already agree, or the page states
	// no wanted state, or the actual state is unknown.
	ReconcileNoop ReconcileAction = "none"
)

// ReconcileFacts are the facts the one reconcile decision reads for one row.
//
// The decision is deliberately small and shared: the flagged tick's reopen
// decision and close pass call it for every row, and POST /api/1.0/reconcile
// calls it for the one row the operator toggled. One function, so the nudge and
// the tick cannot disagree about what a page's `running` field asks for.
type ReconcileFacts struct {
	// Running is the page's `running:` frontmatter value.
	Running bool
	// RunningSet reports whether the page carries a `running` key at all. An
	// absent key is not a stand-down: the page states no wanted state.
	RunningSet bool
	// OperatorFlagged reports a page carrying the operator's own flag, as
	// OperatorFlagged decides it. Such a row counts as running whatever its
	// `running` key says, unless Force is set.
	OperatorFlagged bool
	// Terminal reports a page at `status: completed` or `aborted`. Such a row never
	// counts as running, flagged or not, so it is never opened or switched.
	Terminal bool
	// Force is the request's one-shot "now" flag (the card's Force stop). It
	// drops the flag's override, so the page's own `running` decides: the card
	// writes `running: false` first, and a page that says `running: true` is
	// still never closed by it.
	Force bool
	// Actual is the session's actual state.
	Actual RowActual
	// HoldOrDeferred reports a row the holds keep down: `status: hold`, or a
	// `defer_date` beyond DeferredAutoCloseFloor. Such a row closes a live
	// session and opens nothing.
	HoldOrDeferred bool
	// Mode is the page's `mode:` frontmatter value — the wanted mode, `headless`
	// or `interactive`. Empty or any other value states no wanted mode.
	Mode string
	// ActualMode is the live session's actual mode. It is meaningful only when
	// Actual is RowActualLive; RowModeUnknown or empty means the live session's
	// mode could not be measured, so no switch is decided.
	ActualMode RowMode
}

// OperatorFlagged reports whether a page carries the operator's own flag: the
// flag is set and its provenance is the operator's (`operator` or `legacy`). An
// agent-set flag, or one nobody recorded, does not count.
func OperatorFlagged(flag bool, setBy string) bool {
	return flag && ProvenanceClass(setBy) == ProvenanceOperator
}

// FlagKeepsRunning reports whether the operator's flag makes a row count as
// running whatever its `running` key says. A `completed` or `aborted` page never
// counts as running, flagged or not.
func FlagKeepsRunning(status string, flag bool, setBy string) bool {
	return OperatorFlagged(flag, setBy) && !terminalTaskStatus(strings.TrimSpace(status))
}

// flagKeepsRunning is FlagKeepsRunning for a page read as text fields.
func flagKeepsRunning(fields map[string]string) bool {
	return operatorNamed(fields) && !terminalTaskStatus(strings.TrimSpace(fields["status"]))
}

// FlagLiftsStandDown reports whether the operator's flag lifts the stand-down a
// page's `running: false` states. It is for readers that take `running: false`
// alone as "stood down" and look at neither hold nor `defer_date` themselves: a
// row on hold, or deferred past now, stays down.
func FlagLiftsStandDown(status string, flag bool, setBy, deferDate string, now time.Time) bool {
	return FlagKeepsRunning(status, flag, setBy) && !heldOrDeferred(status, deferDate, now)
}

// heldOrDeferred reports a page on hold or deferred past now.
func heldOrDeferred(status, deferDate string, now time.Time) bool {
	return strings.TrimSpace(status) == "hold" ||
		sweepgate.IsDeferred(now, sweepgate.Task{DeferDate: strings.TrimSpace(deferDate)})
}

// pageStoodDown reports a page read as text fields that says `running: false` with
// nothing lifting it: FlagLiftsStandDown for such a page.
func pageStoodDown(fields map[string]string, now time.Time) bool {
	raw, ok := fields["running"]
	if !ok || !runningSaysStopped(raw) {
		return false
	}
	return !flagKeepsRunning(fields) || heldOrDeferred(fields["status"], fields["defer_date"], now)
}

// wantedRunning folds the page's `running` key and the operator's flag into the
// row's wanted state: whether it should be running, and whether the page states
// a wanted state at all.
func wantedRunning(facts ReconcileFacts) (running, set bool) {
	if facts.Terminal {
		// A finished page never counts as running, so a leftover `running: true`
		// states no wanted state: nothing opens, and nothing closes on it either.
		return false, facts.RunningSet && !facts.Running
	}
	if facts.OperatorFlagged && !facts.Force {
		return true, true
	}
	return facts.Running, facts.RunningSet
}

// DecideReconcile decides what one row's wanted state asks the fleet to do.
//
// Order, first match wins:
//
//  1. HoldOrDeferred — a live session closes; otherwise nothing. Hold and a
//     future defer keep a row down whatever `running` says.
//  2. No wanted state (`running` key absent and no operator flag, or a finished
//     page still carrying `running: true`) — nothing.
//  3. `running: true`, or an operator-flagged row without Force — open when the
//     actual state is proven absent; switch a live session whose actual mode differs from the page's wanted `mode`;
//     nothing when live and the modes agree, or when either is unknown.
//  4. `running: false` — close a live session; nothing when none is live or the
//     actual state is unknown.
func DecideReconcile(facts ReconcileFacts) ReconcileAction {
	if facts.HoldOrDeferred {
		if facts.Actual == RowActualLive {
			return ReconcileClose
		}
		return ReconcileNoop
	}
	running, set := wantedRunning(facts)
	if !set {
		return ReconcileNoop
	}
	if running {
		if facts.Actual == RowActualAbsent {
			return ReconcileOpen
		}
		if facts.Actual == RowActualLive && modeSwitchWanted(facts) {
			return ReconcileSwitch
		}
		return ReconcileNoop
	}
	if facts.Actual == RowActualLive {
		return ReconcileClose
	}
	return ReconcileNoop
}

// modeSwitchWanted reports whether the page's wanted `mode` names a real mode,
// the live session's actual mode is known, and the two differ.
func modeSwitchWanted(facts ReconcileFacts) bool {
	wanted := facts.Mode
	if wanted != SpawnModeHeadless && wanted != SpawnModeInteractive {
		return false
	}
	actual := facts.ActualMode
	if actual != RowModeHeadless && actual != RowModeInteractive {
		return false
	}
	return string(actual) != wanted
}
