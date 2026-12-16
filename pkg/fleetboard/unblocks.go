// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Unblocks is which of the four `Unblocks` values a session carries — what would
// move it forward.
type Unblocks string

const (
	// UnblocksOperator means the session ended its turn on a closer line only the
	// operator can clear.
	UnblocksOperator Unblocks = "operator-keystroke"
	// UnblocksNudge means the session is inactive past the threshold, in execution,
	// holding an open box — the one shape where "go on" is both allowed and useful.
	UnblocksNudge Unblocks = "nudge"
	// UnblocksReap means the anchored task is completed; the session wants closing.
	UnblocksReap Unblocks = "reap/close"
	// UnblocksWorking is everything else. It is the DEFAULT, not a finding: a
	// session with no task cannot be shown to be idle, and inventing a nudge for
	// it would be a guess wearing a classification's clothes.
	UnblocksWorking Unblocks = "working"
)

// UnblocksValues is every value in the fixed set, so a consumer never mistakes
// "none this round" for "this build does not know that class".
var UnblocksValues = []Unblocks{UnblocksOperator, UnblocksNudge, UnblocksReap, UnblocksWorking}

// NudgeSeconds is the inactivity threshold, 30 minutes.
//
// It aligns by VALUE with `manager-predispatch.py`'s STUCK_SECONDS, but the SIGNAL
// differs: that rule measures the task file's mtime, this one the transcript's age.
// A session can carry a freshly-written task file and a stale transcript, or the
// reverse, so the two classify different populations despite agreeing on the number.
const NudgeSeconds = 30 * 60

// TaskMeta is the task facts the Unblocks classification reads.
type TaskMeta struct {
	Status    string
	Phase     string
	OpenBoxes int
	// DeferDate is the raw `defer_date` scalar. It is parsed by the tree's single
	// reader (`pkg.DeferState`), never sliced here.
	DeferDate string
}

// UnblocksFor returns the session's Unblocks value. Order is the whole rule —
// first match wins, and the classes are disjoint by construction.
//
// `age` of +Inf (no transcript at all) counts as past the threshold rather than
// as unknown: "nothing has been written" is the maximal inactive case.
//
// `now` pins the clock for the defer comparison, so a test can construct a
// deferred and an expired row without waiting for either.
func UnblocksFor(
	ctx context.Context,
	sid string,
	age *float64,
	meta *TaskMeta,
	panelIDs, declaredWait map[string]bool,
	now time.Time,
) Unblocks {
	if panelIDs[sid] {
		return UnblocksOperator
	}
	if meta != nil {
		if meta.Status == "completed" {
			return UnblocksReap
		}
		if !declaredWait[sid] &&
			age != nil && *age >= NudgeSeconds &&
			meta.Phase == "execution" &&
			meta.OpenBoxes >= 1 &&
			!isDeferred(ctx, meta, now) {
			return UnblocksNudge
		}
	}
	return UnblocksWorking
}

// isDeferred reports whether the row's task is deferred into the future.
//
// Only DeferDeferred answers true. Due is a wait that has expired, none is no
// defer at all, and invalid is a value that could not be parsed — the last falls
// through to the ordinary nudge rule rather than silently parking a row forever
// on a typo. `build_rows` reports that case in its details.
func isDeferred(ctx context.Context, meta *TaskMeta, now time.Time) bool {
	if meta == nil || meta.DeferDate == "" {
		return false
	}
	state, _, err := pkg.DeferState(ctx, meta.DeferDate, now)
	if err != nil {
		return false
	}
	return state == pkg.DeferDeferred
}
