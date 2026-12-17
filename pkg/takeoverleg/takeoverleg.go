// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package takeoverleg is the Go port of `scripts/takeover-leg.py`: the takeover
// gate that answers whether THIS tier may act on a row.
//
// Every ownership answer comes from pkg.KeeperDetail (the Go mirror of
// owner.py's keeper_detail). This package holds no ownership rule of its own:
// it maps the resolver's (tier, Ownership) answer plus the requested action onto
// one decision line.
package takeoverleg

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Tiers are the asking tiers, in the chain's order.
const (
	TierGoal  = "goal"
	TierTopic = "topic"
	TierFleet = "fleet"
)

// Actions are the actions a tier may ask about.
const (
	ActionNudge = "nudge"
	ActionReap  = "reap"
	ActionOpen  = "open"
)

// Decisions — the first field of the printed line.
const (
	DecisionAct     = "act"
	DecisionHold    = "hold"
	DecisionWaiting = "waiting"
	DecisionReport  = "report"
)

// rank is the chain's order, used only to tell a LOWER owner (hold) from a
// HIGHER one (report). It is not an ownership rule.
var rank = map[string]int{TierGoal: 0, TierTopic: 1, TierFleet: 2}

// Resolver answers which tier keeps a row. The production wiring is
// pkg.KeeperDetail; tests inject a fake.
type Resolver func(
	ctx context.Context,
	vault string,
	goals []string,
	taskTopics []string,
	directory string,
	topicsDir string,
) (string, *pkg.Ownership, []pkg.FellThrough)

// Decide maps one resolver answer plus the requested action onto
// (decision, reason) — the takeover contract as four branches.
//
// cannot-tell is checked first and answers hold: acting on an unmeasurable
// manager would start a second writer over it.
func Decide(asking, action, keeper string, own *pkg.Ownership) (string, string) {
	if own != nil && own.IsCannotTell() {
		return DecisionHold, "cannot-tell (" + own.Describe() + ")"
	}
	if action == ActionOpen {
		return DecisionWaiting,
			"the takeover gate never opens a worker; opening is /supervisor:open's question"
	}
	if keeper == asking {
		return DecisionAct, "this tier is the keeper (" + keeper + ")"
	}
	if rank[asking] > rank[keeper] {
		return DecisionHold, "owned by the " + keeper + " manager"
	}
	return DecisionReport, "the " + keeper + " tier owns it"
}
