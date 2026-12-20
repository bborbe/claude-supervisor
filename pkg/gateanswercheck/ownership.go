// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import "fmt"

// SpawnEdge decides whether `selfID` spawned `producer`. It is the one check this package
// cannot make itself — the Python reads it from `own-park-check.py`, which is another
// member's port — so it arrives as a function and a nil one fails closed.
type SpawnEdge func(selfID, producer string) (bool, string)

// OwnershipInput is the ownership decision's inputs (the Python's checks 3–5).
type OwnershipInput struct {
	// SelfID is this manager's session id.
	SelfID string
	// Producer is the card's producing session.
	Producer string
	// RoleHuman is true when the producer's ledger entry says `role: human`.
	RoleHuman bool
	// Holds are the sessions carrying an operator hold.
	Holds []string
	// HoldsUnreadable is true when the hold store could not be read.
	HoldsUnreadable bool
	// Claims maps a producer to the session that adopted it.
	Claims map[string]string
	// SpawnEdge is the spawn-edge probe; nil fails closed.
	SpawnEdge SpawnEdge
}

// DecideOwnership answers whether this manager may answer a card raised by `producer`, and
// why. Every refusal names its reason, and every unreadable input refuses.
//
// ⚠️ The operator's own workspace (`role: human`) and a session under an operator hold are
// both refusals regardless of ownership: a manager that owns the session still may not answer
// for the operator.
func DecideOwnership(in OwnershipInput) (bool, string) {
	if in.SelfID == "" {
		return false, "no --self session id"
	}
	if in.Producer == "" {
		return false, "card names no producing session"
	}
	if in.RoleHuman {
		return false, "role: human — the operator's own workspace, never a manager's"
	}
	if in.HoldsUnreadable {
		return false, "hold store unreadable"
	}
	for _, held := range in.Holds {
		if held == in.Producer {
			return false, "session carries an operator hold"
		}
	}
	if in.Claims[in.Producer] == in.SelfID && in.SelfID != "" {
		return true, "adopted by this session (ownership claim)"
	}
	if in.SpawnEdge == nil {
		return false, "spawn-edge probe unavailable — ownership cannot be established"
	}
	owned, why := in.SpawnEdge(in.SelfID, in.Producer)
	if !owned {
		if why == "" {
			why = fmt.Sprintf("not spawned by this session (%s)", in.Producer)
		}
		return false, why
	}
	return true, why
}
