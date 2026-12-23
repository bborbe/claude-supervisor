// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// DefaultRowStateLaunchStateTTL is how long one sessionholds snapshot answers
// the row-state surfaces' launch-state reads.
const DefaultRowStateLaunchStateTTL = 2 * time.Second

// LaunchStateWithHoldInspector is the optional supervisor half a cached
// row-state launch-state check needs: the supervisor's own in-flight check plus
// a hold lookup the caller supplies, so the caller can answer many ids from one
// snapshot.
type LaunchStateWithHoldInspector interface {
	LaunchStateWith(ctx context.Context, id string, hold ResumeHold) LaunchState
}

// LaunchStateWith reports the launch state of id using hold for the durable
// lookup, so a caller can pass a snapshot-backed hold.
func (s *supervisor) LaunchStateWith(
	ctx context.Context, id string, hold ResumeHold,
) LaunchState {
	if s.isStarting(id) {
		return LaunchStateStarting
	}
	if s.hold == nil || hold == nil {
		return LaunchStateIdle
	}
	state, _ := hold(ctx, id)
	return launchStateOf(state)
}

// CachedLaunchState answers LaunchState for the row-state surfaces from one
// sessionholds snapshot reused for a short TTL.
//
// Measured 2026-12-23 on the v0.587.0 v16b 300 s profile: the single-row
// `/api/1.0/row-state` route spent 2.25 s of 16.85 s in RowStateSurface.Serve,
// 0.72 s of it launchState → sessionholds.State → inHoldWindow → sessionPane,
// because every poll built a fresh snapshot and ran the WezTerm pane list and
// registry names again. The board polls rows back to back, so one snapshot
// reused for a couple of seconds collapses a whole burst to one read. The
// resume guard and the reconcile decision keep the uncached NewResumeHold: only
// the read-only row-state surfaces use this cache.
type CachedLaunchState struct {
	supervisor any
	deps       sessionholds.Deps
	ttl        time.Duration
	now        func() time.Time

	mu       sync.Mutex
	snapshot *sessionholds.Snapshot
	loadedAt time.Time
}

// NewCachedLaunchState builds a launch-state reader over supervisor and deps. A
// ttl <= 0 uses DefaultRowStateLaunchStateTTL; a nil now uses time.Now.
func NewCachedLaunchState(
	supervisor any,
	deps sessionholds.Deps,
	ttl time.Duration,
	now func() time.Time,
) *CachedLaunchState {
	if ttl <= 0 {
		ttl = DefaultRowStateLaunchStateTTL
	}
	if now == nil {
		now = time.Now
	}
	return &CachedLaunchState{supervisor: supervisor, deps: deps, ttl: ttl, now: now}
}

// LaunchState implements LaunchStateInspector.
func (c *CachedLaunchState) LaunchState(ctx context.Context, id string) LaunchState {
	if withHold, ok := c.supervisor.(LaunchStateWithHoldInspector); ok {
		return withHold.LaunchStateWith(ctx, id, c.hold)
	}
	if inspector, ok := c.supervisor.(LaunchStateInspector); ok {
		return inspector.LaunchState(ctx, id)
	}
	return LaunchStateIdle
}

// hold answers the durable hold lookup from the snapshot, replacing it once the
// TTL has passed. The lock is held across the lookup because a sessionholds
// snapshot loads its sources lazily and is not safe for concurrent use.
func (c *CachedLaunchState) hold(ctx context.Context, id string) (HoldState, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.snapshot == nil || now.Sub(c.loadedAt) >= c.ttl {
		c.snapshot = sessionholds.NewSnapshot(c.deps)
		c.loadedAt = now
	}
	verdict, reason := c.snapshot.State(ctx, id)
	return resumeHoldState(verdict), reason
}
