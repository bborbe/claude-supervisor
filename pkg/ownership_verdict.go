// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// This file is the Go home of `owner.py`'s `verdict_of()` — the ONE place the two
// keep-alive signals (is a session there, and is its loop armed) are combined.
//
// `topic-keepalive.py` delegated to `owner.py`, so porting the topic tier without
// porting the table would leave the port with a second, subtly different
// definition of "does this manager own this subject" — the exact drift
// `owner.py` was introduced to end. The table is reproduced here verbatim, with
// the source's own reasons preserved, and the Python reference is exercised by
// the parity test until it is deleted.

// Ownership verdicts.
const (
	// OwnershipOwner means the session is LIVE and its loop is armed.
	OwnershipOwner = "owner"
	// OwnershipNotOwner is a definite answer: nothing owns this subject now.
	OwnershipNotOwner = "not-owner"
	// OwnershipCannotTell means the probe could not decide, or the loop says the
	// manager is deliberately not running (SLEEPING, UNARMED, INVALID).
	//
	// ⚠️ `cannot-tell` never collapses into `not-owner`. `not-owner` is what
	// licenses a caller to hand the subject to another keeper, so answering it on
	// a failed read licenses a SECOND writer on a subject whose first is merely
	// unmeasurable.
	OwnershipCannotTell = "cannot-tell"
)

// Session probe words. `NONE` is "no value read at all", distinct from every
// probe word so a caller can tell "not read" from "read and unknown".
const (
	SessionVerdictNone      = "NONE"
	SessionVerdictLive      = "LIVE"
	SessionVerdictAbsent    = "ABSENT"
	SessionVerdictUnknown   = "UNKNOWN"
	SessionVerdictAmbiguous = "AMBIGUOUS"
	SessionVerdictMalformed = "MALFORMED"
)

// UndecidableSessionVerdicts are the probe answers that mean "cannot tell", never
// death.
var UndecidableSessionVerdicts = []string{
	SessionVerdictUnknown,
	SessionVerdictAmbiguous,
	SessionVerdictMalformed,
}

// Loop probe words — `manager-liveness.py --state`'s vocabulary, plus this
// package's own word for "the probe could not answer at all".
const (
	LoopStateNone        = "NONE"
	LoopStateOK          = "OK"
	LoopStateWorking     = "WORKING"
	LoopStateLapsed      = "LAPSED"
	LoopStateIdle        = "IDLE"
	LoopStateStale       = "STALE"
	LoopStateStopped     = "STOPPED"
	LoopStateSleeping    = "SLEEPING"
	LoopStateUnarmed     = "UNARMED"
	LoopStateInvalid     = "INVALID"
	LoopStateWrongBranch = "WRONG-BRANCH"
	LoopStateExited      = "EXITED"
	// LoopStateUnreadable is a fact about the INSTRUMENT, not the subject: the
	// probe crashed, could not be executed, or printed a word this package does
	// not know. ⚠️ It is NOT `INVALID` — folding it in would restart a healthy
	// manager on no evidence.
	LoopStateUnreadable = "UNREADABLE"
)

// LoopStates is the closed vocabulary `manager-liveness.py --state` may answer.
// An unrecognised word is the instrument's answer, not the subject's, and is
// read as `UNREADABLE` — never `INVALID`, which the action ladder restarts a
// LIVE manager on.
var LoopStates = []string{
	LoopStateOK,
	LoopStateWorking,
	LoopStateLapsed,
	LoopStateIdle,
	LoopStateStale,
	LoopStateStopped,
	LoopStateSleeping,
	LoopStateUnarmed,
	LoopStateInvalid,
	LoopStateWrongBranch,
	LoopStateExited,
}

// LoopStateKnown reports whether the word is one `--state` may answer.
func LoopStateKnown(state string) bool {
	for _, candidate := range LoopStates {
		if candidate == state {
			return true
		}
	}
	return false
}

// VerdictOf returns `(verdict, reason)` for one `(session, loop)` pair —
// `docs/session-tiers.md` § Keep-alive, in the source's priority order.
//
// A caller that branches on the two signals to choose an ACTION (leave a stopped
// manager alone, restart a live one whose loop is INVALID) is fine — the facts
// are public. A caller that re-derives OWNERSHIP from them is the defect this
// function exists to remove.
func VerdictOf(session, loop string) (string, string) {
	if session == "" {
		session = SessionVerdictNone
	}
	if loop == "" {
		loop = LoopStateNone
	}
	// 1. A deliberate stand-down owns nothing, whatever its session reads.
	if loop == LoopStateStopped {
		return OwnershipNotOwner, "loop-stopped"
	}
	// 2. A date-gated subject is not re-arming until its instant BY DESIGN.
	if loop == LoopStateSleeping {
		return OwnershipCannotTell, "loop-sleeping"
	}
	// 3. Nothing is recorded to own the subject at all. Outranking the remaining
	// loop states is deliberate: a never-started subject beside a stale cadence
	// file is still unowned, and the action a caller takes on it creates the FIRST
	// writer rather than a second.
	if session == SessionVerdictNone {
		return OwnershipNotOwner, "no-session"
	}
	// 4. The instrument could not answer. Never death, never ownership.
	if containsString(UndecidableSessionVerdicts, session) {
		return OwnershipCannotTell, "session-undecidable"
	}
	// 5. The conversation is gone. A definite answer even beside a loop record
	// that cannot be read. (SLEEPING is checked above it deliberately: a
	// date-gated subject whose session died is still not due.)
	if session == SessionVerdictAbsent {
		return OwnershipNotOwner, "session-absent"
	}
	// 6-8. The loop could not be read, for three different reasons, all
	// cannot-tell.
	if loop == LoopStateInvalid {
		return OwnershipCannotTell, "loop-invalid"
	}
	if loop == LoopStateUnreadable {
		return OwnershipCannotTell, "loop-unreadable"
	}
	if loop == LoopStateUnarmed {
		return OwnershipCannotTell, "loop-unarmed"
	}
	if loop == LoopStateWrongBranch {
		return OwnershipCannotTell, "loop-wrong-branch"
	}
	// 9. THE DEFINITION. `IDLE`, `WORKING` and `LAPSED` are OWNERS for the reasons
	// the source states: a second writer must not be opened onto a session that is
	// demonstrably alive.
	if session == SessionVerdictLive && containsString([]string{
		LoopStateOK, LoopStateWorking, LoopStateLapsed, LoopStateIdle, LoopStateStale,
	}, loop) {
		return OwnershipOwner, "live-armed"
	}
	// 10. A caller that named a session but no subject has no loop to read.
	return OwnershipCannotTell, "loop-unread"
}

// containsString reports whether list holds value.
func containsString(list []string, value string) bool {
	for _, candidate := range list {
		if candidate == value {
			return true
		}
	}
	return false
}
