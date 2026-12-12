// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"sync"
	"time"
)

// tokenCache keeps each transcript's decoded per-stamp token sums, so an
// unchanged transcript costs no file read at all.
//
// ⚠️ The key is `(path, size, mtime)` and the value is the DECODED sums, not
// the window total. A transcript that has not changed still answers a different
// number a minute later, because the 15-minute cutoff moves — caching the total
// would freeze the answer. Caching the sums keeps the read and the JSON decode
// one-time while the window filter runs fresh on every call.
type tokenCache struct {
	mu     sync.Mutex
	byPath map[string]tokenCacheEntry
}

// tokenCacheEntry is one transcript's decoded sums, keyed by the 19-character
// UTC stamp of each record. Summing per stamp rather than per record keeps the
// entry small and preserves the window comparison exactly: the filter is on the
// stamp alone, so grouping records that share one stamp cannot change the total.
type tokenCacheEntry struct {
	size    int64
	modTime time.Time
	byStamp map[string]int
}

// newTokenCache builds an empty cache.
func newTokenCache() *tokenCache {
	return &tokenCache{byPath: map[string]tokenCacheEntry{}}
}

// get returns the decoded sums for hit, or false when the entry is missing or
// describes a different version of the file.
func (c *tokenCache) get(hit transcriptHit) (map[string]int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.byPath[hit.path]
	if !ok || entry.size != hit.size || !entry.modTime.Equal(hit.modTime) {
		return nil, false
	}
	return entry.byStamp, true
}

// put records one transcript's decoded sums.
func (c *tokenCache) put(hit transcriptHit, byStamp map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byPath[hit.path] = tokenCacheEntry{
		size:    hit.size,
		modTime: hit.modTime,
		byStamp: byStamp,
	}
}

// prune drops every entry whose transcript was not read this tick, so the cache
// tracks the live fleet rather than every transcript ever seen.
func (c *tokenCache) prune(touched map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for path := range c.byPath {
		if _, ok := touched[path]; !ok {
			delete(c.byPath, path)
		}
	}
}
