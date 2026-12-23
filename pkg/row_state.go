// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// RowSessionState is the actual session state claude-wrapper reports for one
// row.
//
// It is the whole vocabulary a board renders: vault-ui shows the string as-is
// and derives nothing of its own from it, so a wrong state has one place to be
// wrong. It is a different axis from RowState, which classifies a flagged row's
// work for the flagged tick.
type RowSessionState string

const (
	// RowSessionStateNoSession means the row records no session, or its recorded
	// session is proven ended.
	RowSessionStateNoSession RowSessionState = "no session"
	// RowSessionStateStarting means a launch or resume of the row's session is
	// in flight and the session is not yet live.
	RowSessionStateStarting RowSessionState = "starting"
	// RowSessionStateLive means the row's session is running and the page wants
	// it running.
	RowSessionStateLive RowSessionState = "live"
	// RowSessionStateClosing means the row's session is still live and the page
	// asks for it to stop: a close is in progress or being retried.
	RowSessionStateClosing RowSessionState = "closing"
	// RowSessionStateUnknown means the wrapper could not measure the row's
	// session: the registry could not be read, the launch state could not be
	// read, or the recorded session has no claude-wrapper record at all.
	RowSessionStateUnknown RowSessionState = "unknown"
)

// AllRowSessionStates is every state the row-state endpoint can report. It
// exists so a test can iterate the vocabulary rather than list it.
var AllRowSessionStates = []RowSessionState{
	RowSessionStateNoSession,
	RowSessionStateStarting,
	RowSessionStateLive,
	RowSessionStateClosing,
	RowSessionStateUnknown,
}

// RowSessionType is the session's real type: headless or interactive.
type RowSessionType string

// Session types a live session is reported as.
const (
	// RowSessionTypeHeadless is a session claude-wrapper runs itself, with no
	// terminal.
	RowSessionTypeHeadless RowSessionType = "headless"
	// RowSessionTypeInteractive is a session that runs in a terminal.
	RowSessionTypeInteractive RowSessionType = "interactive"
)

// RowStateFacts are the measured facts the row-state derivation reads for one
// row.
type RowStateFacts struct {
	// SessionID is the page's recorded claude_session_id ("" when the page
	// records none).
	SessionID string
	// WantsClosed reports a page that asks its session to stop: running: false,
	// status: hold, or a defer beyond the auto-close floor.
	WantsClosed bool
	// RegistryUnreadable reports a registry read that failed: the state cannot
	// be measured.
	RegistryUnreadable bool
	// LaunchState is the launch-side state of SessionID.
	LaunchState LaunchState
	// Verdict is the liveness verdict for SessionID, nil when no source names
	// the session at all.
	Verdict *LivenessVerdict
	// Child is the daemon's child row for SessionID, nil when absent.
	Child *Session
	// RegistryEntry is the session's live registry entry, nil when absent.
	RegistryEntry *RegistryEntry
	// Mode is the page's wanted mode (`headless` / `interactive`), empty when
	// the page names none. It is the last fallback for the session type: a
	// launch in flight has no child row and no registry entry yet, so the page
	// is the only source that names the mode being launched.
	Mode string
}

// DeriveRowSessionState derives the state string and session type for one row.
//
// Order, first match wins:
//
//  1. no recorded session id -> no session.
//  2. the registry could not be read -> unknown.
//  3. a launch is in flight (launch state starting, or a child row still
//     starting) -> starting.
//  4. a live verdict names the session -> closing when the page wants it
//     closed, live otherwise.
//  5. the launch state could not be read -> unknown.
//  6. no source carries a record of the session -> unknown: the wrapper has
//     never seen it, so it cannot say whether it ended.
//  7. any record exists but none proves the session live -> no session.
func DeriveRowSessionState(facts RowStateFacts) (RowSessionState, RowSessionType) {
	if facts.SessionID == "" {
		return RowSessionStateNoSession, ""
	}
	if facts.RegistryUnreadable {
		return RowSessionStateUnknown, ""
	}
	if facts.LaunchState == LaunchStateStarting ||
		(facts.Child != nil && facts.Child.State == StateStarting) {
		return RowSessionStateStarting, rowSessionTypeOf(facts)
	}
	if facts.Verdict != nil && facts.Verdict.Liveness == LivenessLive {
		if facts.WantsClosed {
			return RowSessionStateClosing, rowSessionTypeOf(facts)
		}
		return RowSessionStateLive, rowSessionTypeOf(facts)
	}
	if facts.LaunchState == LaunchStateUnknown {
		return RowSessionStateUnknown, ""
	}
	if facts.Verdict == nil {
		return RowSessionStateUnknown, ""
	}
	return RowSessionStateNoSession, ""
}

// rowSessionTypeOf answers the session's real type: a wrapper child's own mode
// when it names one, otherwise the registry entrypoint (sdk-cli is headless,
// anything else is an interactive tab), otherwise the page's wanted mode for a
// launch in flight that has neither a child row nor a registry entry yet. Empty
// when no source names the session.
func rowSessionTypeOf(facts RowStateFacts) RowSessionType {
	if facts.Child != nil && facts.Child.State != StateExited {
		switch facts.Child.Mode {
		case string(RowSessionTypeHeadless), string(RowSessionTypeInteractive):
			return RowSessionType(facts.Child.Mode)
		}
		return RowSessionTypeHeadless
	}
	if facts.RegistryEntry != nil {
		if facts.RegistryEntry.Entrypoint == "sdk-cli" {
			return RowSessionTypeHeadless
		}
		return RowSessionTypeInteractive
	}
	switch facts.Mode {
	case string(RowSessionTypeHeadless), string(RowSessionTypeInteractive):
		return RowSessionType(facts.Mode)
	}
	return ""
}
