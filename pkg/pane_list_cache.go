// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"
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
// The inner List runs under the lock, so a concurrent burst of listing
// requests collapses to one `wezterm cli list` spawn: the first request runs
// it and the rest read the result the first one stored. A failed listing is
// never cached — the next call retries rather than serving a remembered empty
// fleet.
type CachedPaneLister struct {
	PaneDriver
	ttl time.Duration
	now func() time.Time

	mu    sync.Mutex
	at    time.Time
	panes []PaneRecord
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
	defer c.mu.Unlock()
	if !c.at.IsZero() && c.now().Sub(c.at) < c.ttl {
		return c.panes, nil
	}
	panes, err := c.PaneDriver.List(ctx)
	if err != nil {
		return nil, err
	}
	c.panes, c.at = panes, c.now()
	return panes, nil
}
