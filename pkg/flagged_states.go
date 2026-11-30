// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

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
// The rule: a row whose `stop_date` is newer than its `flag_set_at` was stopped
// after it was flagged and must not be reopened; only a flag strictly newer than
// the stop reopens it. A nil stamp (absent or unparseable) is fail-closed — absent
// evidence never reopens a retired row.
func standDownHolds(row FlaggedRow) bool {
	if !row.Stopped {
		return false
	}
	return row.StopDate == nil || row.FlagSetAt == nil || !row.FlagSetAt.After(*row.StopDate)
}

// heldStateReason names the state that holds a row before any liveness check, or
// "" when neither applies.
//
// Order matters: the approval inbox outranks a defer, because a `todo` row is the
// operator's decision to make even if it is also dated forward.
func heldStateReason(row FlaggedRow) string {
	if row.Phase == "todo" {
		// The operator's approval inbox. `reportable` tests `status` only, so such
		// a row reads `decision: open` unless this holds it, while
		// `commands/open.md` § P2 refuses it downstream: the approval is the only
		// thing in its way, and the fleet posts one card for these rows.
		return "awaiting-approval"
	}
	if row.Deferred {
		// A `defer_date` in the future. `reportable` admits it so the census can
		// name it; this holds it rather than opening it.
		return "deferred"
	}
	return ""
}
