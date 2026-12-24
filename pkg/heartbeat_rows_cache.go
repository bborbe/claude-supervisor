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

// DefaultHeartbeatRowsCacheTTL is how long one heartbeat store read stays
// fresh for the row-state surfaces. The board polls every row through the
// single-row route; a short TTL collapses those polls into one store read per
// TTL. The reconcile surface and every liveness decision keep the raw reader.
const DefaultHeartbeatRowsCacheTTL = 2 * time.Second

// HeartbeatRowsCache wraps a heartbeat rows read with a short TTL and
// singleflight. Errors are never cached.
type HeartbeatRowsCache struct {
	ttl  time.Duration
	now  func() time.Time
	load func(ctx context.Context) ([]HeartbeatRow, error)
	mu   sync.Mutex
	rows []HeartbeatRow
	at   time.Time
	// valid distinguishes a cached empty result from no cached result.
	valid bool
	// inflight holds the channel of the read in progress; waiters read the
	// cached result after it closes.
	inflight chan struct{}
}

// NewHeartbeatRowsCache wraps load with the given TTL. A nil now uses the wall
// clock; a ttl <= 0 disables caching and passes every call to load.
func NewHeartbeatRowsCache(
	ttl time.Duration, now func() time.Time, load func(ctx context.Context) ([]HeartbeatRow, error),
) *HeartbeatRowsCache {
	if now == nil {
		now = time.Now
	}
	return &HeartbeatRowsCache{ttl: ttl, now: now, load: load}
}

// Rows returns the heartbeat rows, serving a cached list inside the TTL and
// collapsing concurrent misses into one load.
func (c *HeartbeatRowsCache) Rows(ctx context.Context) ([]HeartbeatRow, error) {
	if c.ttl <= 0 || c.load == nil {
		return c.loadFresh(ctx)
	}
	for {
		c.mu.Lock()
		if c.valid && c.now().Sub(c.at) < c.ttl {
			rows := c.rows
			c.mu.Unlock()
			return rows, nil
		}
		if c.inflight != nil {
			wait := c.inflight
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, errors.Wrap(ctx, ctx.Err(), "wait for heartbeat rows")
			}
		}
		wait := make(chan struct{})
		c.inflight = wait
		c.mu.Unlock()

		rows, err := c.load(ctx)

		c.mu.Lock()
		if err == nil {
			c.rows = rows
			c.at = c.now()
			c.valid = true
		}
		c.inflight = nil
		close(wait)
		c.mu.Unlock()
		return rows, err
	}
}

func (c *HeartbeatRowsCache) loadFresh(ctx context.Context) ([]HeartbeatRow, error) {
	if c.load == nil {
		return nil, errors.Errorf(ctx, "no heartbeat rows source is configured")
	}
	return c.load(ctx)
}
