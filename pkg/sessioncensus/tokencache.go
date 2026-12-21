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
//
// offset is the byte position just past the last complete line folded into
// byStamp, so a transcript that grew is read from there instead of re-reading
// the whole 4 MB tail on every 60 s tick. dev and ino identify the file that
// held that prefix, and boundary is the last boundaryBytes bytes ending at
// offset: an incremental append only runs when the file is the same object and
// those bytes still match, so a transcript rewritten or replaced larger at the
// same path falls back to a full tail read instead of corrupting the sums.
type tokenCacheEntry struct {
	size     int64
	modTime  time.Time
	dev      uint64
	ino      uint64
	offset   int64
	boundary []byte
	byStamp  map[string]int
}

// newTokenCache builds an empty cache.
func newTokenCache() *tokenCache {
	return &tokenCache{byPath: map[string]tokenCacheEntry{}}
}

// entry returns the cached entry for path, whether or not it describes the
// current file: the caller decides between an unchanged hit, an incremental
// append and a full re-read.
func (c *tokenCache) entry(path string) (tokenCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.byPath[path]
	return entry, ok
}

// put records one transcript's decoded sums.
func (c *tokenCache) put(path string, entry tokenCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byPath[path] = entry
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
