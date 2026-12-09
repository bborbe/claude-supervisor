// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "time"

// The reasons a flagged row is held for a state that outranks liveness.
//
// They live here rather than in `flagged_tick.go` because `decision` is at its
// cognitive-complexity budget: the checks are one helper call there, and this
// file is the single home for what each state means.
// The held-state tokens are written inline rather than as package constants: the
// rest of the reason set (`reasonBlocked`, `reasonStopped`, …) is a plain string
// set compared against `OpenableEntry.Reason`, and a typed enum here would be the
// only one in the package. Each token's meaning is on the branch that returns it.

// standDownHolds reports whether the operator's stand-down outranks the reopen.
//
// The rule: a row whose stop instant is newer than its `flag_set_at` was stopped
// after it was flagged and must not be reopened; only a flag strictly newer than
// the stop reopens it. A nil stamp (absent or unparseable) is fail-closed — absent
// evidence never reopens a retired row.
//
// marker is the sweep-gate `.stopped` marker's instant when one holds the row.
// It is merged with the page's own `stopped`/`stop_date` so ONE rule decides both
// sources: the marker file and the page field cannot disagree, which is what let
// the tick report a row `open` while the open endpoint refused it `parked`.
func standDownHolds(row FlaggedRow, marker *time.Time) bool {
	// The page's `stop_date` counts only while `stopped` is true: a leftover
	// instant on a page the operator already resumed is not a stand-down.
	var pageStop *time.Time
	if row.Stopped {
		if row.StopDate == nil {
			// A page stand-down with no readable instant is fail-closed.
			return true
		}
		pageStop = row.StopDate
	}
	return stopOutranksFlag(latestStop(pageStop, marker), row.FlagSetAt)
}

// stopOutranksFlag reports whether a stop instant outranks the row's flag: a
// flag strictly newer than the stop reopens the row, anything else holds it. A
// nil stop is no stand-down at all.
func stopOutranksFlag(stop, flag *time.Time) bool {
	if stop == nil {
		return false
	}
	return flag == nil || !flag.After(*stop)
}

// latestStop returns the later of the two stop instants, or nil when neither is
// set. The later one wins: a marker written after the page's `stop_date` is the
// more recent stand-down, and a page `stop_date` newer than a stale marker is the
// operator's newer decision.
func latestStop(pageStop, marker *time.Time) *time.Time {
	switch {
	case pageStop == nil:
		return marker
	case marker == nil:
		return pageStop
	case marker.After(*pageStop):
		return marker
	default:
		return pageStop
	}
}

// heldStateReason names the state that holds a row before any liveness check, or
// "" when neither applies.
//
// Order matters: an UNFLAGGED `todo` row outranks a defer, because it is the
// operator's decision to make even if it is also dated forward. A flagged `todo`
// row is already decided, so a defer outranks it and the deferred branch holds it
// instead.
func heldStateReason(row FlaggedRow) string {
	if row.Phase == "todo" && ProvenanceClass(row.FlagSetBy) != ProvenanceOperator {
		// The operator's approval inbox. `reportable` tests `status` only, so such
		// a row reads `decision: open` unless this holds it, while
		// `commands/open.md` § P2 refuses it downstream: the approval is the only
		// thing in its way, and the fleet posts one card for these rows.
		//
		// An operator-set flag IS the approval (operator ruling 2026-11-15), so a
		// flagged row is not held here: the tick opens it, and its worker's entry
		// path (`vault-cli task work-on`) performs the todo → planning flip with no
		// `approved_*` write. An agent-set or unrecorded flag still holds, and
		// `refusalsFor` refuses it in any case.
		return "awaiting-approval"
	}
	if row.Deferred {
		// A `defer_date` in the future. `reportable` admits it so the census can
		// name it; this holds it rather than opening it.
		return "deferred"
	}
	return ""
}
