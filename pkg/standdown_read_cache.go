// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"
)

// StanddownReadCacheTTL is how long the adopt tick reuses one stand-down row
// read.
//
// The adopt tick's own cadence bounds the freshness requirement: a `running:
// false` written after one tick is seen at the next tick either way. The shared
// VaultReadCacheTTL (45 s) is shorter than the 2-minute adopt tick, so every
// tick paid a cold read of every vault's task list (1,017.44 MB of
// (*FileSubjectReader).subjectPage in the 150 s alloc_space profile on pid
// 30563, 2026-12-21). This TTL covers one tick period plus the tick's own run
// time, so consecutive ticks reuse the rows, and stays under two periods so a
// stand-down is still seen within two ticks.
const StanddownReadCacheTTL = 3 * time.Minute

// StanddownReadCache memoises the stand-down page rows per kind for a TTL.
//
// The cached slice is shared, never copied: callers MUST treat the returned
// rows as read-only and must not modify them in place.
type StanddownReadCache struct {
	ttl time.Duration
	now func() time.Time

	mu      sync.Mutex
	entries map[string]standdownCacheEntry
}

type standdownCacheEntry struct {
	rows []StanddownRow
	at   time.Time
}

// NewStanddownReadCache returns an empty cache. A nil now means time.Now. A ttl
// <= 0 returns nil, which disables caching at every caller.
func NewStanddownReadCache(ttl time.Duration, now func() time.Time) *StanddownReadCache {
	if ttl <= 0 {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &StanddownReadCache{
		ttl:     ttl,
		now:     now,
		entries: map[string]standdownCacheEntry{},
	}
}

// defaultStanddownReadCache is the process-wide cache the daemon's adopt ticks
// share, so the per-family loops do not each pay a cold read.
var defaultStanddownReadCache = NewStanddownReadCache(StanddownReadCacheTTL, nil)

// Rows returns the cached rows for kind, fetching them through fetch on a miss.
//
// An error is never cached: a failed read is retried on the next call rather
// than served as "not stood down" for the rest of the TTL, which would turn a
// vault-api outage into an adoption beside the operator's stand-down.
func (c *StanddownReadCache) Rows(
	ctx context.Context,
	kind string,
	fetch func(context.Context) ([]StanddownRow, error),
) ([]StanddownRow, error) {
	if c == nil {
		return fetch(ctx)
	}
	c.mu.Lock()
	if entry, ok := c.entries[kind]; ok && c.now().Sub(entry.at) < c.ttl {
		rows := entry.rows
		c.mu.Unlock()
		return rows, nil
	}
	c.mu.Unlock()
	rows, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.entries[kind] = standdownCacheEntry{rows: rows, at: c.now()}
	c.mu.Unlock()
	return rows, nil
}
