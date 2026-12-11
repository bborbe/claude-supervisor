// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// eventLogCache folds every `<sid>.events.jsonl` incrementally across reads.
//
// The feed directory holds one append-only log per producer — 10,285 files,
// 217 MB, measured 2026-12-10 — of which only a few hundred change in a day.
// Re-reading and re-unmarshalling all of them on every read was the largest
// allocator in the daemon. The cache keeps, per file, the fold so far and the
// byte offset it reached, and on the next read consumes only what was appended.
//
// Cache key and invalidation, per file path:
//   - size and mtime unchanged → the cached fold is served; the file is not opened.
//   - size grew → the bytes from the stored offset are read and folded on top,
//     provided the byte just before the offset is still the newline the previous
//     fold ended on; anything else means the file was rewritten, and it re-folds.
//   - size shrank, or mtime moved without the size growing → the file was
//     rewritten (the attention watcher's 24 h prune is the common case) and is
//     re-folded from byte zero.
//   - a file no longer listed → its entry is dropped, so its items vanish.
//
// Only complete lines are folded: the offset advances to the last newline, so a
// line still being written is folded on the read after its newline lands.
//
// The fold result is identical to folding the whole file at once: an item is
// open when it has an `open` line, and answered once any other line names it.
//
// It is owned by one TickRunner and is not safe for concurrent use.
type eventLogCache struct {
	files map[string]*eventLogFile
	// readDir lists the feed directory. A test counts listings through it.
	readDir func(name string) ([]os.DirEntry, error)
	// merged is every file's records concatenated in item-id order — the answer
	// items returns. It is rebuilt only when some file's fold or the entry set
	// changed, so the subjects of one pass materialise the fold once between them
	// instead of once each.
	//
	// Callers must not mutate it: every subject of the pass reads the same one.
	merged []FeedRecord
	// dirty is set by any refresh that changed a fold, and by a log appearing or
	// disappearing; the rebuild clears it.
	dirty bool
}

// eventSnapshot is one read of the event logs, handed to every consumer of one
// subject's tick so they fold the directory once between them.
type eventSnapshot struct {
	records []FeedRecord
}

// eventLogItems is the event-log fold this config's readers use: the tick's
// shared snapshot when one is set, a fresh full fold otherwise.
func (c Config) eventLogItems() []FeedRecord {
	if c.events != nil {
		return c.events.records
	}
	return logItems(c.FeedDir)
}

// eventLogFile is one log's fold so far.
type eventLogFile struct {
	size    int64
	modTime time.Time
	offset  int64
	opened  map[string]FeedRecord
	closed  map[string]bool
	// records is the materialised fold, rebuilt only when the fold changes.
	records []FeedRecord
}

func newEventLogCache() *eventLogCache {
	return &eventLogCache{files: map[string]*eventLogFile{}, readDir: os.ReadDir}
}

// items returns every log's folded items, sorted by item id — the same answer
// logItems gives — reading only what changed since the previous call.
//
// The returned slice is the cache's own and a caller must not write to it. It is
// safe to keep: a rebuild swaps in a new slice rather than overwriting this one.
func (c *eventLogCache) items(ctx context.Context, feedDir string) []FeedRecord {
	entries, err := c.readDir(feedDir)
	if err != nil {
		return []FeedRecord{}
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if ctx.Err() != nil {
			return c.snapshot()
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".events.jsonl") {
			continue
		}
		path := filepath.Join(feedDir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		seen[path] = true
		c.refresh(path, info)
	}
	for path := range c.files {
		if !seen[path] {
			delete(c.files, path)
			c.dirty = true
		}
	}
	if c.dirty || c.merged == nil {
		c.rebuild(ctx)
	}
	return c.merged
}

// snapshot is the last complete answer, for a read abandoned part-way.
func (c *eventLogCache) snapshot() []FeedRecord {
	if c.merged == nil {
		return []FeedRecord{}
	}
	return c.merged
}

// rebuild materialises every file's records into one slice in item-id order.
//
// It is the expensive step — on a 10,394-log feed it copies ~160 k records — so
// it runs only when a fold or the entry set changed, never once per subject.
//
// The new slice is built apart from the published one and swapped in only when
// complete: a cancelled read must leave the previous fold intact rather than
// publish a half-built one, and the next call then finds the cache still dirty
// and rebuilds.
func (c *eventLogCache) rebuild(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	total := 0
	for _, file := range c.files {
		select {
		case <-ctx.Done():
			return
		default:
		}
		total += len(file.records)
	}
	out := make([]FeedRecord, 0, total)
	for _, file := range c.files {
		select {
		case <-ctx.Done():
			return
		default:
		}
		out = append(out, file.records...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	c.merged, c.dirty = out, false
}

// refresh brings one file's fold up to date with its current size and mtime.
func (c *eventLogCache) refresh(path string, info os.FileInfo) *eventLogFile {
	size, modTime := info.Size(), info.ModTime()
	file, ok := c.files[path]
	if ok && file.size == size && file.modTime.Equal(modTime) {
		return file
	}
	if ok && size > file.size && file.appendable(path) {
		if file.foldFrom(path, file.offset) {
			file.size, file.modTime = size, modTime
			c.dirty = true
			return file
		}
	}
	file = &eventLogFile{opened: map[string]FeedRecord{}, closed: map[string]bool{}}
	if !file.foldFrom(path, 0) {
		delete(c.files, path)
		c.dirty = true
		return nil
	}
	file.size, file.modTime = size, modTime
	c.files[path] = file
	c.dirty = true
	return file
}

// appendable reports whether the byte just before the stored offset is still the
// newline the previous fold ended on. An offset of zero has nothing before it.
func (f *eventLogFile) appendable(path string) bool {
	if f.offset == 0 {
		return true
	}
	// #nosec G304 -- path is a listed entry of the configured feed directory
	handle, err := os.Open(path)
	if err != nil {
		return false
	}
	defer handle.Close()
	last := make([]byte, 1)
	if _, err := handle.ReadAt(last, f.offset-1); err != nil {
		return false
	}
	return last[0] == '\n'
}

// foldFrom folds the complete lines from offset on into the file's fold and
// advances the offset past the last newline. It reports false when the file
// cannot be read.
func (f *eventLogFile) foldFrom(path string, offset int64) bool {
	// #nosec G304 -- path is a listed entry of the configured feed directory
	handle, err := os.Open(path)
	if err != nil {
		return false
	}
	defer handle.Close()
	if _, err := handle.Seek(offset, io.SeekStart); err != nil {
		return false
	}
	raw, err := io.ReadAll(handle)
	if err != nil {
		return false
	}
	cut := bytes.LastIndexByte(raw, '\n')
	if cut < 0 {
		f.offset = offset
		f.records = foldRecords(f.opened, f.closed)
		return true
	}
	foldLines(raw[:cut+1], f.opened, f.closed)
	f.offset = offset + int64(cut+1)
	f.records = foldRecords(f.opened, f.closed)
	return true
}

// foldLines folds complete event-log lines into opened and closed. A blank or
// malformed line, or one with no item id, is skipped.
func foldLines(raw []byte, opened map[string]FeedRecord, closed map[string]bool) {
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var event eventLine
		if err := json.Unmarshal(line, &event); err != nil {
			continue
		}
		if event.ItemID == "" {
			continue
		}
		if event.Type == "open" {
			opened[event.ItemID] = FeedRecord{
				SessionID: event.SessionID,
				ItemID:    event.ItemID,
				Kind:      event.Kind,
				Event:     event.Event,
				Detail:    event.Detail,
				TS:        event.TS,
			}
			continue
		}
		closed[event.ItemID] = true
	}
}

// foldRecords is the fold's answer: every opened item in id order, `open` until
// a close names it, `answered` after.
func foldRecords(opened map[string]FeedRecord, closed map[string]bool) []FeedRecord {
	ids := make([]string, 0, len(opened))
	for id := range opened {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]FeedRecord, 0, len(ids))
	for _, id := range ids {
		rec := opened[id]
		rec.State = "open"
		if closed[id] {
			rec.State = "answered"
		}
		out = append(out, rec)
	}
	return out
}
