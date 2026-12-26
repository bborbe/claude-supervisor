// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"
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

// vaultReadCacheIndexRowBytes is the conservative estimate of one retained
// IndexRow including its decoded strings and slices. The struct carries 15
// fields (about 280 bytes) against VaultAPIRow's 872, and the decoded strings
// are the same handful the projection names (title, id, vault, path), so 512
// keeps the actual retained rows under the same 256 MiB budget with room to
// spare.
const vaultReadCacheIndexRowBytes = 512

// VaultReadCache memoises decoded vault-api row lists for a bounded age and
// size, collapsing concurrent misses for the same request.
//
// The cached slice is shared, never copied: callers MUST treat the returned rows
// as read-only and must not sort or modify them in place. Copying a 60,000-row
// task list per hit would allocate more than the download it replaces, so the
// immutability is the contract rather than an implementation detail.
type VaultReadCache struct {
	*rowListCache[VaultAPIRow]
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
	return &VaultReadCache{
		rowListCache: newRowListCache[VaultAPIRow](
			ttl,
			maxEntries,
			DefaultVaultReadCacheMaxBytes,
			vaultReadCacheRowBytes,
			now,
		),
	}
}

// IndexRowCache is VaultReadCache over the compact IndexRow lists: same TTL,
// bounds, single-flight and Clear semantics, a smaller per-row estimate.
type IndexRowCache struct {
	*rowListCache[IndexRow]
}

// NewIndexRowCache returns an empty compact-row cache. A nil now means time.Now.
// A ttl <= 0 returns nil, which disables caching at every caller.
func NewIndexRowCache(
	ttl time.Duration,
	maxEntries int,
	now func() time.Time,
) *IndexRowCache {
	if ttl <= 0 {
		return nil
	}
	return &IndexRowCache{
		rowListCache: newRowListCache[IndexRow](
			ttl,
			maxEntries,
			DefaultVaultReadCacheMaxBytes,
			vaultReadCacheIndexRowBytes,
			now,
		),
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

// defaultVaultIndexReadCache backs the compact index reads of
// VaultAPIClientFromEnv clients, so the flagged tick, the session census and
// the due-park index share one compact list per TTL.
var defaultVaultIndexReadCache = NewIndexRowCache(
	VaultReadCacheTTL,
	DefaultVaultReadCacheMaxEntries,
	nil,
)

// RefreshVaultReads drops every cached row list, so the next read downloads the
// rows. It is for a caller that has just written a page and is about to act on
// the row it changed. Both the full-row and the compact caches are cleared, so
// a caller of either read shape never sees a pre-write list.
func RefreshVaultReads() {
	defaultVaultReadCache.Clear()
	defaultVaultIndexReadCache.Clear()
}

// Clear drops every entry. A fetch already in flight is not stored.
func (c *VaultReadCache) Clear() {
	if c == nil || c.rowListCache == nil {
		return
	}
	c.rowListCache.clear()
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
	if c == nil || c.rowListCache == nil {
		started := time.Now()
		rows, err := fetch(ctx)
		return rows, started, err
	}
	return c.rowListCache.rowsAt(ctx, key, fetch)
}

// Clear drops every entry. A fetch already in flight is not stored.
func (c *IndexRowCache) Clear() {
	if c == nil || c.rowListCache == nil {
		return
	}
	c.rowListCache.clear()
}

// RowsAt returns the cached compact rows for key, fetching them through fetch
// on a miss. It carries the same contract as VaultReadCache.RowsAt.
func (c *IndexRowCache) RowsAt(
	ctx context.Context,
	key string,
	fetch func(context.Context) ([]IndexRow, error),
) ([]IndexRow, time.Time, error) {
	if c == nil || c.rowListCache == nil {
		started := time.Now()
		rows, err := fetch(ctx)
		return rows, started, err
	}
	return c.rowListCache.rowsAt(ctx, key, fetch)
}
