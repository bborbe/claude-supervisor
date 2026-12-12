// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// frontmatterReadFunc parses one page's frontmatter. It is a field rather than a
// direct call so a test can count the reads the cache actually performs;
// production always uses readFrontmatter.
type frontmatterReadFunc func(ctx context.Context, path string) (map[string]string, error)

// cachedFrontmatterKeys is the whole of what the cache retains per page.
//
// ⚠️ The cache stores ONLY these keys, not the page's full frontmatter. That is
// a memory fix, not tidiness: measured on the live daemon 2026-12-12, retaining
// the full decoded frontmatter of the 15 309 pages on disk held **116.86 MB of a
// 315 MB live heap (37 %)**, and the two consumers between them read exactly
// these three keys (`pkg/terminal_task.go` and `pkg/keepalive_page_source.go`).
// Under the 384 MiB GOMEMLIMIT that retention clamped `NextGC` down to the live
// set, so a collection started the moment the heap grew — ~9.6 GCs a second.
//
// ⚠️ Adding a consumer for a new key means adding it HERE first. A key that is
// not listed is absent from every cached page, and `fields` prunes on a miss as
// well as on a hit, so the absence is consistent rather than intermittent.
var cachedFrontmatterKeys = []string{"claude_session_id", "status", "defer_date"}

// retainFrontmatterKeys copies only the cached keys out of a page's full
// frontmatter, so what the cache holds is the three entries it serves rather
// than the ~30 the page carries. It never mutates its input.
func retainFrontmatterKeys(fields map[string]string) map[string]string {
	kept := make(map[string]string, len(cachedFrontmatterKeys))
	for _, key := range cachedFrontmatterKeys {
		if value, ok := fields[key]; ok {
			kept[key] = value
		}
	}
	return kept
}

// frontmatterStamp is what the cache stores per page.
//
// ⚠️ The key is `(absolute path, mtime, size)`, and all three are load-bearing:
//
//   - the path alone is not enough — the page's CONTENT is what changes;
//   - the size alone misses a same-length rewrite;
//   - the mtime is compared with `time.Time.Equal`, i.e. at full filesystem
//     precision (nanoseconds on APFS). A second-granularity comparison would
//     miss an in-place rewrite landing inside the same second as the read it
//     is meant to invalidate — which is exactly the shape a task page edited at
//     turn end produces.
//
// A page whose (mtime, size) pair is unchanged is served without an `os.Open`.
// Anything else — a touch, an append, an in-place rewrite that changes the
// length, a rename onto this path — re-reads it.
type frontmatterStamp struct {
	modTime time.Time
	size    int64
	// fields is the parsed frontmatter, pruned to `cachedFrontmatterKeys`. It is
	// SHARED with every caller, so it must be treated as read-only: mutating it
	// would corrupt every later read of the same page. Copying it per read would
	// restore the allocation churn this cache exists to remove.
	fields map[string]string
}

// FrontmatterCache serves a page's frontmatter from memory while its
// `(mtime, size)` pair is unchanged, so a scan over a task directory opens only
// the pages that actually changed.
//
// It exists because the reaper's resolver reads EVERY task page in EVERY
// configured vault for EVERY live session, once per tick: measured 2026-12-10 on
// the live daemon, 15 309 pages x N sessions per 15-minute tick was the single
// largest CPU consumer in the process (`readFrontmatter` 24.5 % of all samples,
// 90 % of it from `dirAnchoredTaskResolver.Resolve`), and the garbage it made
// drove GC to a further ~34 %.
//
// ⚠️ The cache holds at most one entry per page currently on disk: `retain`
// drops the entries a directory listing no longer carries, so a renamed or
// deleted page cannot leave a dead entry behind. That bound matters because
// this is a memory-sensitive process.
type FrontmatterCache struct {
	mutex   sync.Mutex
	entries map[string]frontmatterStamp
	read    frontmatterReadFunc
}

// NewFrontmatterCache builds a cache that parses a miss with read. A nil read
// means readFrontmatter.
func NewFrontmatterCache(read frontmatterReadFunc) *FrontmatterCache {
	if read == nil {
		read = readFrontmatter
	}
	return &FrontmatterCache{entries: map[string]frontmatterStamp{}, read: read}
}

// fields returns the page's frontmatter, re-reading it only when its
// `(mtime, size)` pair differs from the cached one.
func (c *FrontmatterCache) fields(ctx context.Context, path string) (map[string]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		// A page that has gone must not keep answering from the cache: the next
		// question about this path is about a DIFFERENT file if one is created
		// here later, and a stale entry would answer it with the old content.
		c.forget(path)
		return nil, errors.Wrap(ctx, err, "stat failed")
	}
	if fields, ok := c.lookup(path, info); ok {
		return fields, nil
	}
	fields, err := c.read(ctx, path)
	if err != nil {
		c.forget(path)
		return nil, err
	}
	// ⚠️ Prune on the MISS path too, and return the pruned map. A caller that
	// reads a key outside `cachedFrontmatterKeys` must see the same absence on
	// the first read as on every cached read after it; returning the full map
	// here would make the key present once and then vanish.
	kept := retainFrontmatterKeys(fields)
	c.store(path, info, kept)
	return kept, nil
}

// lookup returns the cached frontmatter when the page's stamp is unchanged.
func (c *FrontmatterCache) lookup(path string, info os.FileInfo) (map[string]string, bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	entry, ok := c.entries[path]
	if !ok {
		return nil, false
	}
	if entry.size != info.Size() || !entry.modTime.Equal(info.ModTime()) {
		return nil, false
	}
	return entry.fields, true
}

// store records the frontmatter under the stamp it was read at.
//
// ⚠️ The stamp is the one taken BEFORE the read, and that is deliberate. A page
// rewritten between the stat and the open is cached under the older stamp, so
// the very next lookup sees a mismatch and re-reads it — the cache degrades to
// one extra read, never to a stale answer.
func (c *FrontmatterCache) store(path string, info os.FileInfo, fields map[string]string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.entries[path] = frontmatterStamp{
		modTime: info.ModTime(),
		size:    info.Size(),
		fields:  fields,
	}
}

// forget drops one path's entry.
func (c *FrontmatterCache) forget(path string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.entries, path)
}

// retain drops every entry under dir that paths — the directory's current
// listing, sorted as `filepath.Glob` returns it — no longer carries. It is what
// bounds the cache to the pages actually on disk.
//
// A cancelled context stops the sweep early rather than finishing it: the sweep
// only bounds MEMORY, so leaving entries behind on shutdown costs nothing a
// restart does not fix, and the caller is going away anyway.
func (c *FrontmatterCache) retain(ctx context.Context, dir string, paths []string) {
	prefix := dir + string(filepath.Separator)
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for path := range c.entries {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		if i := sort.SearchStrings(paths, path); i >= len(paths) || paths[i] != path {
			delete(c.entries, path)
		}
	}
}

// size reports how many pages are cached. It exists for the tests that pin the
// retain bound.
func (c *FrontmatterCache) size() int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return len(c.entries)
}
