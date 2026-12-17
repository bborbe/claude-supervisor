// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"fmt"
	"strings"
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
// an unchanged index, so the walk reads page content again only when a page was
// added, removed or written. The listing and the build come from ONE page list,
// so a vault-api failure or a context deadline cannot leave a fingerprint from
// one enumeration describing an index built from another.
type TaskIndexCache struct {
	// gate is a one-slot channel rather than a sync.Mutex so a caller waiting
	// on another caller's build can still give up when its context ends.
	gate        chan struct{}
	fingerprint string
	index       Index
	built       bool
}

// NewTaskIndexCache builds an empty cache.
func NewTaskIndexCache() *TaskIndexCache {
	c := &TaskIndexCache{gate: make(chan struct{}, 1)}
	c.gate <- struct{}{}
	return c
}

// Index returns the task index, rebuilding it only when the page fingerprint
// changed since the last build.
//
// Concurrent callers serialise on the build: the walk is CPU- and
// allocation-heavy, and two probes arriving together must not double it. A
// caller whose context ends while it waits returns an empty index instead of
// blocking past its deadline.
func (c *TaskIndexCache) Index(ctx context.Context, cfg Config) Index {
	select {
	case <-ctx.Done():
		return emptyIndex()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	pages := listPageFiles(ctx, cfg)
	if ctx.Err() != nil {
		// A partial listing must not be cached as the whole vault set: its
		// fingerprint would match only itself, and the next call would trust it.
		return emptyIndex()
	}
	fingerprint := pageFingerprint(pages)
	if c.built && fingerprint == c.fingerprint {
		return c.index
	}
	index := buildTaskIndexFrom(pages)
	c.fingerprint = fingerprint
	c.index = index
	c.built = true
	return index
}

// emptyIndex is the index an ended context returns.
func emptyIndex() Index {
	return Index{Titles: map[string][]string{}, Meta: map[string]TaskMeta{}}
}

// pageFingerprint folds every candidate page's path, size and modification time
// into one string. It reads no file content.
func pageFingerprint(pages []pageFile) string {
	var b strings.Builder
	for _, file := range pages {
		fmt.Fprintf(&b, "%s|%d|%d\n", file.path, file.size, file.modTime.UnixNano())
	}
	return b.String()
}
