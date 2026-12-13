// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion

import "strings"

// LedgerRecord is the narrow slice of a spawn-ledger row the router reads.
//
// The ledger is the ONE authority on who a session is (`session-ownership.py`); this router
// must not grow a second opinion from a pane title or an entrypoint.
type LedgerRecord struct {
	// Role is what the spawn ran as: `manager`, `human`, or empty.
	Role string `json:"role"`
	// Mode is how the spawn ran: `headless`, or empty for a tab.
	Mode string `json:"mode"`
}

// VerdictWorker is the one classification that routes a question to a manager.
const VerdictWorker = "worker"

// VerdictAllow is every classification that lets the operator's own modal render.
const VerdictAllow = "allow"

// IsManager reports whether a session was never itself spawned, or was spawned AS a manager.
//
// ⚠️ **Absence from the ledger means manager, and that is deliberate.** `/supervisor:open`
// starts a manager in a plain tab, which writes no record, so absence is the common case for
// managers. ONLY an explicit `role: manager` marks a spawned manager; a record with no role
// reads as a worker, because a pre-field record cannot be told apart and defaulting the other
// way would drop the whole fleet's gates.
func IsManager(sessionID string, ledger map[string]LedgerRecord) bool {
	if sessionID == "" {
		return false
	}
	record, ok := ledger[sessionID]
	if !ok {
		return true
	}
	return record.Role == "manager"
}

// IsHuman reports whether the session is the operator's own workspace rather than a delegate.
//
// ⚠️ **The default here is the OPPOSITE of IsManager's.** ONLY an explicit `role: human`
// counts, so an unrecorded session is never silently excluded. The two defaults point opposite
// ways because the failure directions do.
func IsHuman(sessionID string, ledger map[string]LedgerRecord) bool {
	if sessionID == "" {
		return false
	}
	return ledger[sessionID].Role == "human"
}

// IsHeadless reports whether the session was SPAWNED headless, whatever its live entrypoint says.
//
// ⚠️ **The ledger `mode` is consulted before the live entrypoint, and it wins.** A headless
// spawn resumed under another launcher carries both entrypoints and reports `cli` at question
// time; routing it as a tab worker produced two `no_covering_manager` timeouts in the
// 2026-12-07/08 measurement.
func IsHeadless(sessionID string, ledger map[string]LedgerRecord) bool {
	if sessionID == "" {
		return false
	}
	return ledger[sessionID].Mode == "headless"
}

// Classify decides whether a session's question may be routed to its manager.
//
// `ledgerOK` false means the store could not be read — never "nobody is recorded" — and it
// fails open. `entrypoint` is the live `CLAUDE_CODE_ENTRYPOINT`; only `cli` is a tab, and the
// ledger's headless flag is checked first because the live value is not proof of a tab.
//
// Every branch that is not a worker returns the reason it is not, so a record can never leave
// the routing question ambiguous.
func Classify(
	sessionID string,
	ledger map[string]LedgerRecord,
	ledgerOK bool,
	entrypoint string,
) (verdict, reason string) {
	if !ledgerOK {
		return VerdictAllow, "ledger-unreadable"
	}
	if IsManager(sessionID, ledger) {
		return VerdictAllow, "not-a-worker"
	}
	if IsHuman(sessionID, ledger) {
		return VerdictAllow, "operator-session"
	}
	if IsHeadless(sessionID, ledger) {
		return VerdictAllow, "headless-session"
	}
	if strings.TrimSpace(entrypoint) != "cli" {
		return VerdictAllow, "not-a-tab-session"
	}
	return VerdictWorker, ""
}
