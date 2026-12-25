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

// VaultReadCacheTTL is how long one vault-api row-list answer is reused by the
// daemon's callers.
//
// It sits strictly below the fastest tick that reads the index (the session
// census, 60 s), so every census tick still reads fresh rows while the duplicate
// reads inside a tick and between adjacent ticks collapse to one download.
// Measured 2026-12-21 on pid 3293 (v0.571.3, 150 s alloc_space):
// HTTPVaultAPIClient.ListFields 1,891.24 MB (28.71 %) and ListVault 737.55 MB
// (11.20 %) = 17.52 MB/s — the session census reads the same unfiltered
// task/goal/topic lists twice per tick (Source.readIndex and the fleet Rows),
// the adopt tick lists the same vault once per exited manager, sweepgate
// resolves the same subject listings per subject, and taskRowByTitle re-lists
// per lookup.
const VaultReadCacheTTL = 45 * time.Second

// DefaultVaultReadCacheMaxEntries bounds the cache's entry count.
//
// One entry is one decoded row list, so the bound is what keeps a long-lived
// daemon from retaining every projection it ever asked for. 64 covers the
// daemon's projections (three kinds unfiltered, per vault, per field list) with
// room for the goal/topic lists without eviction churn.
const DefaultVaultReadCacheMaxEntries = 64

// DefaultVaultReadCacheMaxBytes bounds the estimated retained rows memory.
//
// The daemon runs under GOMEMLIMIT=1024MiB. On the v0.597.2 heap profile
// (22:16) the cache retained 439 MB of an 882 MB live heap, so NextGC clamped to
// the live set and the collector ran continuously (GC 219.77 s of 321.09 s in a
// 300 s window). Row count alone does not bound that: one 70,000-row task
// projection is ~61 MB, and several projections of the same vault can fill the
// entry cap. The budget keeps the cache well below the live-heap ceiling; the
// least-recently-used entry is evicted first.
const DefaultVaultReadCacheMaxBytes = 256 << 20

// vaultReadCacheRowBytes is the conservative estimate of one retained
// VaultAPIRow including its decoded strings and slices (the struct alone is
// 872 bytes). The v0.597.8 inuse heap (03:05, `/tmp/h5978-inuse-0305.pb.gz`)
// measured the rows retained under the 256 MiB estimate at 302.2 MB —
// `fetchListRows.func1` 181.7 MB plus `encoding/json/v2.makeString` 120.5 MB —
// about 2,415 bytes per retained row at the 131,072-row budget, so 2048 let
// the real heap run ~13 % past the budget. 2560 keeps the actual retained rows
// under the 256 MiB budget (measured live heap 708 MB, HeapAlloc 804 MB,
// NextGC 952 MB against GOMEMLIMIT=1024MiB).
const vaultReadCacheRowBytes = 2560

// VaultReadCache memoises decoded vault-api row lists for a bounded age and
// size, collapsing concurrent misses for the same request.
//
// The cached slice is shared, never copied: callers MUST treat the returned rows
// as read-only and must not sort or modify them in place. Copying a 60,000-row
// task list per hit would allocate more than the download it replaces, so the
// immutability is the contract rather than an implementation detail.
type VaultReadCache struct {
	ttl        time.Duration
	maxEntries int
	maxBytes   int64
	now        func() time.Time

	mu       sync.Mutex
	entries  map[string]vaultReadCacheEntry
	inflight map[string]chan struct{}
	// clearedAt is the last Clear: a fetch that started before it must not be
	// stored after it, or the rows Clear dropped would come straight back.
	clearedAt time.Time
}

type vaultReadCacheEntry struct {
	rows []VaultAPIRow
	// at is the fetch's start; it is what RowsAt returns for freshness and what
	// the TTL is measured from. lastUsed is only for LRU eviction.
	at       time.Time
	lastUsed time.Time
}

// NewVaultReadCache returns an empty cache. A nil now means time.Now. A ttl <= 0
// returns nil, which disables caching at every caller.
func NewVaultReadCache(
	ttl time.Duration,
	maxEntries int,
	now func() time.Time,
) *VaultReadCache {
	if ttl <= 0 {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	if maxEntries <= 0 {
		maxEntries = DefaultVaultReadCacheMaxEntries
	}
	return &VaultReadCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		maxBytes:   DefaultVaultReadCacheMaxBytes,
		now:        now,
		entries:    map[string]vaultReadCacheEntry{},
		inflight:   map[string]chan struct{}{},
	}
}

// defaultVaultReadCache backs VaultAPIClientFromEnv, so every in-process caller
// of the daemon shares one cache without threading it through each wiring site —
// the same shape declaredwait.defaultReader uses.
var defaultVaultReadCache = NewVaultReadCache(
	VaultReadCacheTTL,
	DefaultVaultReadCacheMaxEntries,
	nil,
)

// RefreshVaultReads drops every cached row list, so the next read downloads the
// rows. It is for a caller that has just written a page and is about to act on
// the row it changed.
func RefreshVaultReads() { defaultVaultReadCache.Clear() }

// Clear drops every entry. A fetch already in flight is not stored.
func (c *VaultReadCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]vaultReadCacheEntry{}
	c.clearedAt = c.now()
}

// Rows returns the cached rows for key, fetching them through fetch on a miss.
//
// An entry younger than ttl is served without calling fetch. Concurrent misses
// for the same key collapse to one fetch: the leader fetches while waiters wait
// on the in-flight signal, honouring their own context, then re-check the cache.
// An error is never cached, so a waiter that wakes after a failed leader becomes
// the new leader and retries with its own context.
func (c *VaultReadCache) Rows(
	ctx context.Context,
	key string,
	fetch func(context.Context) ([]VaultAPIRow, error),
) ([]VaultAPIRow, error) {
	rows, _, err := c.RowsAt(ctx, key, fetch)
	return rows, err
}

// RowsAt is Rows plus the instant the served rows were fetched: the fetch's
// START for a miss, and the entry's own fetch start for a hit (and for a waiter
// that joined another caller's fetch). A consumer that guards on a page's mtime
// uses this instant so a row list is never trusted as newer than the read that
// produced it — the 45 s TTL can otherwise serve rows fetched well before the
// caller asked.
func (c *VaultReadCache) RowsAt(
	ctx context.Context,
	key string,
	fetch func(context.Context) ([]VaultAPIRow, error),
) ([]VaultAPIRow, time.Time, error) {
	if c == nil {
		started := time.Now()
		rows, err := fetch(ctx)
		return rows, started, err
	}
	for {
		c.mu.Lock()
		if entry, ok := c.entries[key]; ok && c.now().Sub(entry.at) < c.ttl {
			rows, at := entry.rows, entry.at
			entry.lastUsed = c.now()
			c.entries[key] = entry
			c.mu.Unlock()
			return rows, at, nil
		}
		if ch, ok := c.inflight[key]; ok {
			c.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, time.Time{}, errors.Wrapf(ctx, ctx.Err(), "waiting for vault-api read %s", key)
			}
		}
		ch := make(chan struct{})
		c.inflight[key] = ch
		c.mu.Unlock()

		started := c.now()
		rows, err := fetch(ctx)

		c.mu.Lock()
		if err == nil {
			c.storeLocked(key, rows, started)
		}
		delete(c.inflight, key)
		close(ch)
		c.mu.Unlock()
		if err != nil {
			return nil, time.Time{}, err
		}
		return rows, started, nil
	}
}

// storeLocked records one fetched row list with the fetch's START time,
// dropping expired entries and then the least-recently-used entry until both
// the entry cap and the retained-bytes budget fit.
func (c *VaultReadCache) storeLocked(key string, rows []VaultAPIRow, at time.Time) {
	if at.Before(c.clearedAt) {
		return
	}
	now := c.now()
	for k, entry := range c.entries {
		if now.Sub(entry.at) >= c.ttl {
			delete(c.entries, k)
		}
	}
	newBytes := int64(len(rows)) * vaultReadCacheRowBytes
	if c.maxBytes > 0 && newBytes > c.maxBytes {
		// One row list larger than the whole budget is not cached: retaining it
		// would evict every other entry and still exceed the budget.
		delete(c.entries, key)
		return
	}
	delete(c.entries, key)
	for len(c.entries) >= c.maxEntries ||
		(c.maxBytes > 0 && c.retainedBytesLocked()+newBytes > c.maxBytes) {
		oldestKey := ""
		var oldest time.Time
		for k, entry := range c.entries {
			used := entry.lastUsed
			if used.IsZero() {
				used = entry.at
			}
			if oldestKey == "" || used.Before(oldest) {
				oldestKey, oldest = k, used
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.entries, oldestKey)
	}
	c.entries[key] = vaultReadCacheEntry{rows: rows, at: at, lastUsed: now}
}

// retainedBytesLocked estimates the memory held by cached row lists. The
// caller must hold c.mu.
func (c *VaultReadCache) retainedBytesLocked() int64 {
	var total int64
	for _, entry := range c.entries {
		total += int64(len(entry.rows)) * vaultReadCacheRowBytes
	}
	return total
}
