// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// eventLogCache folds every `<sid>.events.jsonl` across reads, retaining only
// what a consumer can emit.
//
// The feed directory holds one append-only log per producer — 10,480 files,
// 213 MB, measured 2026-12-11 — of which only a few hundred change in a day.
// Re-reading and re-unmarshalling all of them on every read was the largest
// allocator in the daemon, so the cache keeps each file's fold and re-folds a
// file only when its size or mtime moves.
//
// Cache key and invalidation, per file path:
//   - size and mtime unchanged → the cached fold is served; the file is not opened.
//   - size or mtime changed → the file is re-folded from byte zero. The previous
//     fold is dropped first, so a rewritten or pruned file cannot keep stale items.
//   - a file no longer listed → its entry is dropped, so its items vanish.
//
// Only complete lines are folded: a line still being written is folded on the
// read after its newline lands.
//
// The fold result is identical to folding the whole file at once: an item is
// open when it has an `open` line, and answered once any other line names it.
// What the cache retains is narrower than what it folds: a record's Detail is
// kept only for the shapes a consumer renders — a gate, an idle record, or a Stop
// record (see compactRecord) — because Detail is the fold's dominant retained
// term and no other shape is ever read. The item set and every record's State are
// unchanged, so the cache still answers exactly what a full fold answers.
//
// It is owned by one TickRunner and is not safe for concurrent use.
type eventLogCache struct {
	files map[string]*eventLogFile
	// readDir lists the feed directory. A test counts listings through it.
	readDir func(name string) ([]os.DirEntry, error)
	// now is the clock scanTTL is measured against; nil means time.Now.
	now func() time.Time
	// scanTTL bounds how often the feed directory is listed and every log stat'ed.
	// Within the window items() answers the cached snapshot without touching the
	// directory; zero means every call scans.
	//
	// ⚠️ The tick calls items() once per subject, and a pass over the armed
	// subjects runs for about a minute. Measured 2026-12-20 on a 240 s profile:
	// `items()` → `entry.Info()` → `os.Lstat` was 2.83 s of a 40.67 s profile —
	// 9,595 `.events.jsonl` files stat'ed once per subject (19 subjects in a
	// pass). The scan is now shared by every subject inside one scanTTL window,
	// so a subject reads a feed no older than scanTTL instead of paying a full
	// stat sweep of the directory.
	scanTTL time.Duration
	// scannedAt is when the last listing sweep finished. Zero before the first.
	scannedAt time.Time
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

// defaultEventScanTTL is how long one feed listing and stat sweep is reused
// across subjects. Ten seconds bounds a subject's feed staleness at ten seconds
// while collapsing a 19-subject pass's ~19 sweeps to about five.
const defaultEventScanTTL = 10 * time.Second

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
//
// It does not hold its own copy of the records: those live once, in the
// cache's merged slice, and indices names the positions this file owns there.
// Because merged is sorted globally by ItemID, a file's records are not
// contiguous, so an offset and a count cannot identify them — the positions
// themselves are kept.
type eventLogFile struct {
	size    int64
	modTime time.Time
	// indices are the positions of this file's records inside the published
	// merged slice. They are recomputed against the new slice on every rebuild.
	indices []int32
	// fresh is a just-folded file's records, held until the next publish. It is
	// nil both before a fold and after the records have been merged, so folded —
	// not len(fresh) — is what says whether fresh is meaningful.
	fresh []FeedRecord
	// folded is set when fresh holds this file's current fold. It is the
	// discriminator because a file that folds to zero records still folds:
	// len(fresh) == 0 would read that as unchanged and resurrect stale indices.
	folded bool
}

func newEventLogCache() *eventLogCache {
	return &eventLogCache{
		files:   map[string]*eventLogFile{},
		readDir: os.ReadDir,
		now:     time.Now,
		scanTTL: defaultEventScanTTL,
	}
}

// items returns every log's folded items, sorted by item id — the same answer
// logItems gives — reading only what changed since the previous call.
//
// Within scanTTL of the previous scan the cached snapshot is answered without
// listing the directory; a scan in flight when the context ends leaves
// scannedAt untouched, so the next call scans again.
//
// The returned slice is the cache's own and a caller must not write to it. It is
// safe to keep: a rebuild swaps in a new slice rather than overwriting this one.
func (c *eventLogCache) items(ctx context.Context, feedDir string) []FeedRecord {
	if c.scanTTL > 0 && !c.scannedAt.IsZero() && c.merged != nil &&
		c.now().Sub(c.scannedAt) < c.scanTTL {
		return c.merged
	}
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
	// A rebuild cancelled mid-flight leaves the cache dirty (or merged nil): do
	// not stamp scannedAt, so the next call scans again instead of serving an
	// unfinished snapshot for a full TTL.
	if c.merged != nil && !c.dirty {
		c.scannedAt = c.now()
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
// It is the expensive step — on a 10,480-log feed it copies ~160 k records — so
// it runs only when a fold or the entry set changed, never once per subject.
//
// The slice is assembled from two sources: a file folded since the last publish
// contributes its fresh records, and an unchanged file contributes the records
// its indices name in the current merged slice. The result is sorted globally
// by ItemID, then each file's indices are recomputed against it through one
// ItemID-to-position map.
//
// The new slice, the new indices and the map are built entirely in locals and
// committed in one assignment at the end: a cancelled read must leave the
// previous slice, every file's indices and dirty exactly as they were rather
// than publish a half-built one, and the next call then finds the cache still
// dirty and rebuilds.
func (c *eventLogCache) rebuild(ctx context.Context) {
	if stop(ctx) {
		return
	}
	out, ok := c.assemble(ctx)
	if !ok {
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	indices, ok := c.reindex(ctx, out)
	if !ok {
		return
	}

	// Commit: nothing is assigned before the whole result is complete, so a
	// cancelled read leaves the previous slice, indices and dirty untouched.
	c.merged = out
	for path, next := range indices {
		file := c.files[path]
		file.indices = next
		file.fresh = nil
		file.folded = false
	}
	c.dirty = false
}

// stop reports whether the context is cancelled, so a rebuild can abandon its
// work before publishing anything.
func stop(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// assemble builds the next merged slice from the two sources: a folded file's
// fresh records and an unchanged file's records named by its indices.
func (c *eventLogCache) assemble(ctx context.Context) ([]FeedRecord, bool) {
	total := 0
	for _, file := range c.files {
		if stop(ctx) {
			return nil, false
		}
		if file.folded {
			total += len(file.fresh)
		} else {
			total += len(file.indices)
		}
	}
	out := make([]FeedRecord, 0, total)
	for _, file := range c.files {
		if stop(ctx) {
			return nil, false
		}
		if file.folded {
			out = append(out, file.fresh...)
			continue
		}
		for _, idx := range file.indices {
			out = append(out, c.merged[idx])
		}
	}
	return out, true
}

// reindex maps every file's records to their positions in the sorted slice
// through one ItemID-to-position map, so a file costs its own record count
// rather than a scan of the whole slice.
func (c *eventLogCache) reindex(ctx context.Context, out []FeedRecord) (map[string][]int32, bool) {
	pos := make(map[string]int32, len(out))
	for i, rec := range out {
		if stop(ctx) {
			return nil, false
		}
		pos[rec.ItemID] = int32(i)
	}
	indices := make(map[string][]int32, len(c.files))
	for path, file := range c.files {
		if stop(ctx) {
			return nil, false
		}
		var next []int32
		if file.folded {
			next = make([]int32, 0, len(file.fresh))
			for _, rec := range file.fresh {
				next = append(next, pos[rec.ItemID])
			}
		} else {
			next = make([]int32, 0, len(file.indices))
			for _, idx := range file.indices {
				next = append(next, pos[c.merged[idx].ItemID])
			}
		}
		indices[path] = next
	}
	return indices, true
}

// refresh brings one file's fold up to date with its current size and mtime.
//
// An unchanged file is served from cache without being opened. A changed file is
// re-folded from byte zero: the fold is cheap relative to the parse, and a
// whole-file re-fold cannot keep an item a rewrite removed.
func (c *eventLogCache) refresh(path string, info os.FileInfo) {
	size, modTime := info.Size(), info.ModTime()
	if file, ok := c.files[path]; ok && file.size == size && file.modTime.Equal(modTime) {
		return
	}
	records := foldEventLog(path)
	if records == nil {
		// Unreadable is treated exactly as disappeared: the entry is dropped and
		// its records are gone from the next rebuild. It is deliberately not the
		// zero-record fold below — a transient read error must not publish an
		// empty file.
		if _, ok := c.files[path]; ok {
			delete(c.files, path)
			c.dirty = true
		}
		return
	}
	// A changed file contributes fresh records; its indices stay stale until the
	// next rebuild recomputes them against the new merged slice. The struct is
	// mutated in place rather than replaced so a cancelled rebuild still finds
	// the previous indices exactly as they were.
	file, ok := c.files[path]
	if !ok {
		file = &eventLogFile{}
		c.files[path] = file
	}
	file.size, file.modTime = size, modTime
	file.fresh, file.folded = records, true
	c.dirty = true
}

// foldLines folds complete event-log lines into opened and closed. A blank or
// malformed line, or one with no item id, is skipped.
func foldLines(raw []byte, opened map[string]FeedRecord, closed map[string]bool) {
	// Repeated values — a file's session id on every record, the handful of kinds
	// and events — are decoded fresh per line by json.Unmarshal, so the fold
	// retained a copy per record. Measured 2026-12-14 on the live feed (3 498
	// files, 71 250 open records): SessionID 2.56 MB for 2 080 distinct values,
	// Kind/Event/Pane ~1 MB for under 400 distinct. Interning each repeated field
	// against one copy per fold drops the duplicates; ItemID and Detail are unique
	// per record and stay as decoded.
	interned := map[string]string{}
	intern := func(s string) string {
		if s == "" {
			return ""
		}
		if existing, ok := interned[s]; ok {
			return existing
		}
		interned[s] = s
		return s
	}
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
				SessionID: intern(event.SessionID),
				ItemID:    event.ItemID,
				Kind:      intern(event.Kind),
				Event:     intern(event.Event),
				Detail:    event.Detail,
				TS:        event.TS,
				Pane:      intern(string(event.Pane)),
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
		out = append(out, compactRecord(rec))
	}
	return out
}

// compactRecord drops the fields no consumer reads from a record that is not a
// gate, an idle record, or a Stop record.
//
// Detail is the fold's dominant retained term — the decoded `detail` of every
// item — and only three shapes are ever rendered: a raised gate (`IsOpenGate`
// reads Detail to honour the `later (on …)` exemption), an idle record (the
// sweep-gate's subject heartbeat), and a Stop record (`IsExternalWait` reads
// Detail for the `⏰ Ends:` marker). Every other record reaches a consumer only
// for its ItemID, SessionID, Kind, Event and State — the fields `ReadFeed`'s
// per-session collapse and `normalizeStoreItem` read.
//
// An answered record is never a gate (`IsOpenGate` returns false on `answered`
// before it reads Detail), so its Detail is safe to drop whatever its Kind.
func compactRecord(rec FeedRecord) FeedRecord {
	if rec.Kind == "idle" || rec.Event == "Stop" {
		return rec
	}
	if rec.State != "answered" && (rec.Kind == "permission" || rec.Kind == "question") {
		return rec
	}
	rec.Detail = ""
	rec.Mechanism = ""
	return rec
}
