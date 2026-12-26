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

// rowListCache memoises decoded vault-api row lists for a bounded age and size,
// collapsing concurrent misses for the same request. It is the shared engine
// behind VaultReadCache (full VaultAPIRow lists) and IndexRowCache (compact
// IndexRow lists), so the two caches obey the same TTL, bounds, single-flight
// and Clear semantics.
type rowListCache[T any] struct {
	ttl        time.Duration
	maxEntries int
	maxBytes   int64
	rowBytes   int64
	now        func() time.Time

	mu       sync.Mutex
	entries  map[string]rowListCacheEntry[T]
	inflight map[string]chan struct{}
	// clearedAt is the last Clear: a fetch that started before it must not be
	// stored after it, or the rows Clear dropped would come straight back.
	clearedAt time.Time
}

type rowListCacheEntry[T any] struct {
	rows []T
	// at is the fetch's start; it is what the cache returns for freshness and
	// what the TTL is measured from. lastUsed is only for LRU eviction.
	at       time.Time
	lastUsed time.Time
}

func newRowListCache[T any](
	ttl time.Duration,
	maxEntries int,
	maxBytes int64,
	rowBytes int64,
	now func() time.Time,
) *rowListCache[T] {
	if now == nil {
		now = time.Now
	}
	if maxEntries <= 0 {
		maxEntries = DefaultVaultReadCacheMaxEntries
	}
	return &rowListCache[T]{
		ttl:        ttl,
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		rowBytes:   rowBytes,
		now:        now,
		entries:    map[string]rowListCacheEntry[T]{},
		inflight:   map[string]chan struct{}{},
	}
}

// clear drops every entry. A fetch already in flight is not stored.
func (c *rowListCache[T]) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]rowListCacheEntry[T]{}
	c.clearedAt = c.now()
}

// rowsAt returns the cached rows for key, fetching them through fetch on a miss.
//
// An entry younger than ttl is served without calling fetch. Concurrent misses
// for the same key collapse to one fetch: the leader fetches while waiters wait
// on the in-flight signal, honouring their own context, then re-check the cache.
// An error is never cached, so a waiter that wakes after a failed leader becomes
// the new leader and retries with its own context. The returned instant is the
// fetch's START on a miss and the entry's own fetch start on a hit.
func (c *rowListCache[T]) rowsAt(
	ctx context.Context,
	key string,
	fetch func(context.Context) ([]T, error),
) ([]T, time.Time, error) {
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
func (c *rowListCache[T]) storeLocked(key string, rows []T, at time.Time) {
	if at.Before(c.clearedAt) {
		return
	}
	now := c.now()
	for k, entry := range c.entries {
		if now.Sub(entry.at) >= c.ttl {
			delete(c.entries, k)
		}
	}
	newBytes := int64(len(rows)) * c.rowBytes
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
	c.entries[key] = rowListCacheEntry[T]{rows: rows, at: at, lastUsed: now}
}

// retainedBytesLocked estimates the memory held by cached row lists. The
// caller must hold c.mu.
func (c *rowListCache[T]) retainedBytesLocked() int64 {
	var total int64
	for _, entry := range c.entries {
		total += int64(len(entry.rows)) * c.rowBytes
	}
	return total
}
