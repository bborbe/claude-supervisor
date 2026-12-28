// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"sync"
	"time"
)

// FeedCache is an incremental fold of the attention event logs for the read-only
// callers outside the tick loop (the fleet board and the jump resolver).
//
// Those callers built a fresh Config with no event snapshot and called
// ReadFeedRecords, so every call folded every `<sid>.events.jsonl` from byte zero:
// on the v0.591.1 30 s allocation profile (09:39:35) `sweepgate.logItems` was
// 390.89 MB (32.08 % of all allocations), of which os.ReadFile 192.41 MB and
// foldLines 110.16 MB. One cache per process keeps each file's fold and re-folds
// only what changed, the same incremental read the tick's eventLogCache does.
//
// The listing TTL is 2 s so a board or jump read still sees a newly written log
// promptly while repeated reads inside the TTL reuse the same listing and fold.
type FeedCache struct {
	mu    sync.Mutex
	cache *eventLogCache
}

// NewFeedCache returns an empty feed cache.
func NewFeedCache() *FeedCache {
	cache := newEventLogCache()
	cache.scanTTL = 2 * time.Second
	return &FeedCache{cache: cache}
}

// sharedFeedCache is the process-wide cache the board and jump read through.
var sharedFeedCache = NewFeedCache()

// SharedFeedCache returns the process-wide feed cache.
func SharedFeedCache() *FeedCache {
	return sharedFeedCache
}

// ReadFeedRecords is ReadFeedRecords over the cached event-log fold.
//
// The returned maps and slices are shared with the cache and must not be
// mutated; ReadFeedRecords itself only reads them.
func (f *FeedCache) ReadFeedRecords(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, error) {
	out, all, _, err := f.readFeedRecordsWithEvents(ctx, cfg, now)
	return out, all, err
}

// readFeedRecordsWithEvents is ReadFeedRecords over the cached fold plus the
// event-log records it already folded, so a caller needing the Stop records
// pays no second fold.
func (f *FeedCache) readFeedRecordsWithEvents(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, []FeedRecord, error) {
	f.mu.Lock()
	if f.cache == nil {
		f.cache = NewFeedCache().cache
	}
	records := f.cache.items(ctx, cfg.FeedDir)
	f.mu.Unlock()
	cfg.events = &eventSnapshot{records: records}
	return readFeedRecordsWithEvents(ctx, cfg, now)
}
