// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "strings"

// VerdictSkipBlocked is the refusal for a subject whose every open row is parked on
// something that names its own reopen — a future defer date, an explicit stand-down,
// or a self-close. Ported from `pane-wake-guard.py`'s `blocked_reason` branch.
//
// ⚠️ It is distinct from VerdictSkipStateUnreadable on purpose: a readable reason is
// evidence, an unreadable one is the absence of evidence. Only the latter fails closed.
const VerdictSkipBlocked = "skip:blocked"

// blockedReasonPrefixes are the reasons that name their own reopen. A subject parked on
// one of these is idle BY DESIGN: its screen is an empty composer and its state reads
// OK/IDLE, so no screen check can tell it from a lapse — only this branch can.
//
// ⚠️ An operator card is deliberately absent: `operator-card:<id>` must still wake the
// manager that is waiting on it, so that reason falls through to the screen verdict.
var blockedReasonPrefixes = []string{"future-date:", "stood-down", "self-close"}

// PaneGuardVerdictWithReason is `pane-wake-guard.py`'s `verdict()` in full: the subject's
// own blocked reason is considered BEFORE the screen, in the same order the Python uses.
//
// `blockedReason` is the subject's answer to "why is nothing moving", read from its rows
// by the caller. `SubjectStateUnreadable` means the read failed rather than answered, and
// is refused for the same reason an unreadable state is — a spurious wake types into a
// pane whose session then closes it for good.
//
// Kept separate from PaneGuardVerdict so the existing screen-only callers and their tests
// are untouched: this function delegates every screen decision to it.
func PaneGuardVerdictWithReason(
	text *string,
	allowMachineWait bool,
	subjectState string,
	blockedReason string,
) string {
	if blockedReason == SubjectStateUnreadable {
		return VerdictSkipStateUnreadable
	}
	for _, prefix := range blockedReasonPrefixes {
		if strings.HasPrefix(blockedReason, prefix) {
			return VerdictSkipBlocked
		}
	}
	return PaneGuardVerdict(text, allowMachineWait, subjectState)
}
