// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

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

// ReconcileAction is what one row's wanted state asks the fleet to do.
type ReconcileAction string

const (
	// ReconcileOpen means the page wants a session and none is live: open or
	// resume one.
	ReconcileOpen ReconcileAction = "open"
	// ReconcileClose means the page says the row should stop (or is held or
	// deferred) and a session is live: close it through the close guards.
	ReconcileClose ReconcileAction = "close"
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
	// Actual is the session's actual state.
	Actual RowActual
	// HoldOrDeferred reports a row the holds keep down: `status: hold`, or a
	// `defer_date` beyond DeferredAutoCloseFloor. Such a row closes a live
	// session and opens nothing.
	HoldOrDeferred bool
}

// DecideReconcile decides what one row's wanted state asks the fleet to do.
//
// Order, first match wins:
//
//  1. HoldOrDeferred — a live session closes; otherwise nothing. Hold and a
//     future defer keep a row down whatever `running` says.
//  2. No wanted state (`running` key absent) — nothing.
//  3. `running: true` — open when the actual state is proven absent; nothing
//     when live or unknown.
//  4. `running: false` — close a live session; nothing when none is live or the
//     actual state is unknown.
func DecideReconcile(facts ReconcileFacts) ReconcileAction {
	if facts.HoldOrDeferred {
		if facts.Actual == RowActualLive {
			return ReconcileClose
		}
		return ReconcileNoop
	}
	if !facts.RunningSet {
		return ReconcileNoop
	}
	if facts.Running {
		if facts.Actual == RowActualAbsent {
			return ReconcileOpen
		}
		return ReconcileNoop
	}
	if facts.Actual == RowActualLive {
		return ReconcileClose
	}
	return ReconcileNoop
}
