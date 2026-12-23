// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"sync"
	"time"
)

// DefaultVaultIndexCacheTTL bounds how long one vault's answer-tier index is
// reused.
//
// The answer-tier resolver reads the vault index to decide which manager must
// answer a worker's park. Measured 2026-12-22 on the v0.584.8 300 s profile:
// `answerTierResolver.Resolve` 1.75 s, of which `vaultIndexFor` 0.85 s —
// `fleetboard.VaultIndexFromVaultAPI` (ListVault 0.33 s + Page 0.26 s + build)
// on every resolve. The index answers "which goal/topic owns this task", which
// moves only when a page is created, renamed or edited; 5 s keeps the answer
// fresh enough for a park while collapsing a burst of question registrations
// and answer-tier probes to one build.
const DefaultVaultIndexCacheTTL = 5 * time.Second

// VaultIndexCache memoises VaultIndexFromLiveVaultAPI per vault root for a
// short TTL, collapsing concurrent misses for the same vault to one build.
//
// The returned index is shared and must be treated as read-only: the eager
// index (built by VaultIndexFromVaultAPI) never mutates after construction, and
// loadTaskOnce returns before touching its loaded map when no lazy loader is
// set.
type VaultIndexCache struct {
	ttl  time.Duration
	now  func() time.Time
	load func(context.Context, string) *VaultIndex

	mu       sync.Mutex
	entries  map[string]vaultIndexEntry
	inflight map[string]chan struct{}
}

type vaultIndexEntry struct {
	index *VaultIndex
	at    time.Time
}

// NewVaultIndexCache returns an empty cache. A ttl <= 0 returns nil, which
// disables caching at every caller; a nil now means time.Now.
func NewVaultIndexCache(ttl time.Duration, now func() time.Time) *VaultIndexCache {
	if ttl <= 0 {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &VaultIndexCache{
		ttl:      ttl,
		now:      now,
		load:     loadVaultIndexLive,
		entries:  map[string]vaultIndexEntry{},
		inflight: map[string]chan struct{}{},
	}
}

// loadVaultIndexLive reads one vault's index from the live vault-api.
func loadVaultIndexLive(ctx context.Context, vault string) *VaultIndex {
	return VaultIndexFromLiveVaultAPI(ctx, []string{vault})
}

// For returns the vault index for vault, reading it from the live vault-api on
// a miss. A nil cache or nil index means "uncached" / "unreadable": an
// unreadable index is never cached, so the next call retries.
func (c *VaultIndexCache) For(ctx context.Context, vault string) *VaultIndex {
	if c == nil {
		return VaultIndexFromLiveVaultAPI(ctx, []string{vault})
	}
	if c.load == nil {
		c.load = loadVaultIndexLive
	}
	for {
		c.mu.Lock()
		if c.entries == nil {
			c.entries = map[string]vaultIndexEntry{}
		}
		if c.inflight == nil {
			c.inflight = map[string]chan struct{}{}
		}
		if entry, ok := c.entries[vault]; ok && c.now().Sub(entry.at) < c.ttl {
			index := entry.index
			c.mu.Unlock()
			return index
		}
		if ch, ok := c.inflight[vault]; ok {
			c.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		ch := make(chan struct{})
		c.inflight[vault] = ch
		c.mu.Unlock()

		started := c.now()
		index := c.load(ctx, vault)

		c.mu.Lock()
		if index != nil {
			c.entries[vault] = vaultIndexEntry{index: index, at: started}
		}
		delete(c.inflight, vault)
		close(ch)
		c.mu.Unlock()
		return index
	}
}
