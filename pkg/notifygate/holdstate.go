// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

// HoldState is the three-state answer of the Hold-window question.
//
// ⚠️ **HoldUnreadable is not NotHeld.** This predicate decides whether a real escalation is
// PUBLISHED, so a broken transport must never swallow a gate: the caller names the failure and
// still escalates. Collapsing the third state into "not held" silently is the failure this type
// exists to make impossible.
type HoldState int

const (
	// NotHeld means the question was answered: this session carries no hold.
	NotHeld HoldState = iota
	// Held means an explicit hold, or a pane parked in the role map's Hold window.
	Held
	// HoldUnreadable means the pane listing could NOT be read, so the question is unanswered.
	HoldUnreadable
)

// PaneLookup resolves a session id to a pane id within a listing, reporting whether it found one.
type PaneLookup func(target string, listing []Pane) (any, bool)

// InHoldWindow reports whether a session sits in the role map's Hold window.
//
// A missing or unreadable role map is the documented fallback to explicit holds only, and answers
// NotHeld — it is NOT the unanswered third state. Only an unreadable PANE LISTING is.
func InHoldWindow(target string, holdWindow *int, listing []Pane, lookup PaneLookup) HoldState {
	if holdWindow == nil {
		return NotHeld
	}
	if listing == nil {
		return HoldUnreadable
	}
	pane, found := lookup(target, listing)
	if !found {
		return NotHeld
	}
	window := PaneWindow(pane, listing)
	if window != nil && *window == *holdWindow {
		return Held
	}
	return NotHeld
}

// IsHeld reports whether this session carries a hold.
//
// An explicit hold wins outright; otherwise the answer is the Hold-window verdict, including its
// unreadable state. An empty session id is NotHeld without consulting either source — the Python
// short-circuited there, and a lookup for "" would match a pane whose id renders empty.
func IsHeld(sessionID string, explicitHolds map[string]any, inWindow HoldState) HoldState {
	if sessionID == "" {
		return NotHeld
	}
	if _, isHold := explicitHolds[sessionID].(map[string]any); isHold {
		return Held
	}
	return inWindow
}
