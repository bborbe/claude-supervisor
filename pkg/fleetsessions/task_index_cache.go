// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// TaskIndexCache memoises BuildTaskIndex while the pages it walked are unchanged.
//
// The index is derived from every task and goal page in every vault: the walk
// opens every page's head and reads a stamped page in full — ~2 700 files on
// this machine. The answer-tier probe calls the walk on every answer and every
// park wake; measured 2026-12-17 on the running daemon (v0.526.0, 30 s CPU
// profile at 229 % CPU) `fleetsessions.BuildTaskIndex` held 16.36 % of the
// profile and its allocations (`readStamped` 22.5 GB of 63.5 GB) drove a 55.8 %
// GC share. The same walk can exceed the 10 s probe deadline: the log shows
// `answer-tier probe ... unavailable: context deadline exceeded` repeating for
// the parked sessions.
//
// A page's (path, size, mtime) triple is the fingerprint: unchanged triples mean
// an unchanged index, so the walk runs again only when a page was added,
// removed or written. The fingerprint itself only lists directories and stats
// each entry — it reads no file content.
type TaskIndexCache struct {
	mu          sync.Mutex
	fingerprint string
	index       Index
	built       bool
}

// NewTaskIndexCache builds an empty cache.
func NewTaskIndexCache() *TaskIndexCache {
	return &TaskIndexCache{}
}

// Index returns the task index, rebuilding it only when the page fingerprint
// changed since the last build.
//
// Concurrent callers serialise on the build: the walk is CPU- and
// allocation-heavy, and two probes arriving together must not double it.
func (c *TaskIndexCache) Index(ctx context.Context, cfg Config) Index {
	c.mu.Lock()
	defer c.mu.Unlock()
	fingerprint := pageFingerprint(ctx, cfg)
	if c.built && fingerprint == c.fingerprint {
		return c.index
	}
	index := BuildTaskIndex(ctx, cfg)
	c.fingerprint = fingerprint
	c.index = index
	c.built = true
	return index
}

// pageFingerprint folds every candidate page's path, size and modification time
// into one string. It reads no file content.
func pageFingerprint(ctx context.Context, cfg Config) string {
	var b strings.Builder
	walkPageFiles(ctx, cfg, func(file pageFile) {
		fmt.Fprintf(&b, "%s|%d|%d\n", file.path, file.size, file.modTime.UnixNano())
	})
	return b.String()
}
