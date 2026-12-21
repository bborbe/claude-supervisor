// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// PaneListCacheTTL is how long one `wezterm cli list` answer is reused by the
// pane listing route.
//
// The board and the pane joiner each poll GET /api/1.0/panes in a burst — one
// request per session — and every request used to spawn its own `wezterm cli
// list` (the top claude-wrapper cost in the 2026-12-21 00:07 30 s profile:
// 0.31 s of 4.31 s). A listing is read-only and a pane id does not change
// between calls in a burst; half a second collapses a burst to one spawn while
// a newly opened pane is visible to the next poll. The write paths (Activate,
// ActivateTab, Kill) call the driver's own List directly and never read this
// cache.
const PaneListCacheTTL = 500 * time.Millisecond

// CachedPaneLister reuses one pane listing for ttl.
//
// A burst of listing requests collapses to one `wezterm cli list` spawn: the
// first caller runs it while the rest wait on the in-flight signal and then
// re-enter List — reading the fresh result if it succeeded, or taking over as
// the new leader if it failed (a failed listing is never cached, so a failure
// is retried by the next caller with its own context). A waiter honours its own
// context while waiting, so a slow or hung listing does not stall a cancelled
// request. The cached slice is copied on the way in and out, so a caller that
// mutates the returned slice cannot corrupt the cache.
type CachedPaneLister struct {
	PaneDriver
	ttl time.Duration
	now func() time.Time

	mu       sync.Mutex
	at       time.Time
	panes    []PaneRecord
	inflight chan struct{}
}

// NewCachedPaneLister wraps inner so List reuses its answer for ttl. A nil now
// means time.Now; a ttl <= 0 returns inner unchanged.
func NewCachedPaneLister(
	inner PaneDriver,
	ttl time.Duration,
	now func() time.Time,
) PaneDriver {
	if inner == nil || ttl <= 0 {
		return inner
	}
	if now == nil {
		now = time.Now
	}
	return &CachedPaneLister{PaneDriver: inner, ttl: ttl, now: now}
}

// List serves the cached listing inside the ttl and forwards the inner error
// unchanged otherwise.
func (c *CachedPaneLister) List(ctx context.Context) ([]PaneRecord, error) {
	c.mu.Lock()
	if !c.at.IsZero() && c.now().Sub(c.at) < c.ttl {
		panes := clonePaneRecords(c.panes)
		c.mu.Unlock()
		return panes, nil
	}
	if ch := c.inflight; ch != nil {
		c.mu.Unlock()
		select {
		case <-ch:
			return c.List(ctx)
		case <-ctx.Done():
			return nil, errors.Wrap(ctx, ctx.Err(), "waiting for the pane listing failed")
		}
	}
	ch := make(chan struct{})
	c.inflight = ch
	c.mu.Unlock()

	panes, err := c.PaneDriver.List(ctx)

	c.mu.Lock()
	if err == nil {
		c.panes, c.at = clonePaneRecords(panes), c.now()
	}
	c.inflight = nil
	close(ch)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return clonePaneRecords(panes), nil
}

// clonePaneRecords returns a copy of in, preserving nil.
func clonePaneRecords(in []PaneRecord) []PaneRecord {
	if in == nil {
		return nil
	}
	out := make([]PaneRecord, len(in))
	copy(out, in)
	return out
}
