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
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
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
// The daemon shares one cache between the tick runner and the board readers
// (SharedFeedCache): the tick and the read-only callers folded the same feed
// into two independent caches, measured on the v0.599.0 inuse heap at 17:50 as
// 142.43 MB (TickRunner.eventSnapshotFor) + 76.95 MB (FeedCache.ReadFeedRecords).
// mu guards every call; each caller states its own listing TTL through
// itemsWithTTL (the tick 180 s, the board readers 2 s).
type eventLogCache struct {
	mu    sync.Mutex
	files map[string]*eventLogFile
	// scanDir lists the feed directory. A test counts listings through it.
	scanDir func(ctx context.Context, dir string) ([]bulkdir.Entry, error)
	// now is the clock the listing TTL reads; nil means time.Now.
	now func() time.Time
	// scanTTL overrides eventScanTTL when positive. The tick uses the package
	// bound; FeedCache uses a shorter one so a board read still sees a new log
	// promptly.
	scanTTL time.Duration
	// scanAt is when scanEntries was taken; zero means no listing is held.
	scanAt time.Time
	// scanEntries is the feed directory listing reused for eventScanTTL, so a
	// pass over many subjects lists the directory once instead of per subject.
	scanEntries []bulkdir.Entry
	// scanFeedDir is the directory scanEntries was listed from; a different
	// directory is never served the cached listing.
	scanFeedDir string
	// itemsComplete is true after an items call processed every entry of the
	// current listing and published merged. A cached listing carries the same
	// sizes and mtimes the last complete call already refreshed, so a later call
	// inside the TTL can return merged without walking every entry again.
	itemsComplete bool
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

// eventScanTTL bounds how long one feed-directory listing is reused across
// subjects.
//
// tickSubject calls eventSnapshotFor per subject so each subject's fold reads
// the feed fresh; the listing itself (one getattrlistbulk scan of ~9,700
// entries) does not need to be repeated per subject. The listing carries each
// file's size and mtime, so a log appended or created inside the window is
// folded on the first tick after the TTL expires — a feed at most
// eventScanTTL old — while each subject's refresh still re-reads every log
// whose size or mtime moved since the listing.
//
// A pass over ~20 subjects runs for ~20–40 s, so the earlier 10 s bound
// re-listed the directory 2–4 times per pass: bulkdir.ScanDir 0.50 s of a 300 s
// profile on v0.588.0 and 0.97 s on v0.587.3. A 60 s bound still re-listed
// under load when a pass exceeded a minute: on the v0.597.4 300 s profile
// (22:46) `eventLogCache.scan` was 0.72 s of the 2.93 s sweepgate root
// (bulkdir.ScanDir over ~9,700 entries). 180 s keeps one listing per pass even
// when a pass stretches past a minute, while still bounding the listing's age
// to three minutes — far under the 15-minute sweep interval, and the per-file
// refresh still re-reads every log whose size or mtime moved.
const eventScanTTL = 180 * time.Second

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
	// opened and closed are the file's fold state carried across ticks so an
	// appended log folds only the lines written since offset instead of re-reading
	// and re-parsing the whole file from byte zero. They are rebuilt from zero on
	// any rewrite (a smaller size, an unchanged size with a moved mtime, a changed
	// fingerprint before offset, or a read failure).
	opened map[string]FeedRecord
	closed map[string]bool
	// offset is the byte position just past the last folded newline. Bytes after
	// it are an incomplete trailing line and stay unfolded until its newline lands.
	offset int64
	// fingerprint is the up-to-64 bytes ending at offset when the fold was last
	// updated: an append keeps them, a rewrite changes them.
	fingerprint []byte
}

// eventFoldFingerprint is how many bytes before the cached offset the append
// check compares.
const eventFoldFingerprint = 64

// readEventFingerprint returns the bytes ending at offset, at most
// eventFoldFingerprint of them.
func readEventFingerprint(handle *os.File, offset int64) ([]byte, bool) {
	n := int64(eventFoldFingerprint)
	if offset < n {
		n = offset
	}
	if n <= 0 {
		return nil, true
	}
	buf := make([]byte, n)
	read, err := handle.ReadAt(buf, offset-n)
	if err != nil && err != io.EOF {
		return nil, false
	}
	if int64(read) != n {
		return nil, false
	}
	return buf, true
}

func newEventLogCache() *eventLogCache {
	return &eventLogCache{files: map[string]*eventLogFile{}, scanDir: bulkdir.ScanDir}
}

// items returns every log's folded items, sorted by item id — the same answer
// logItems gives — reading only what changed since the previous call.
//
// The returned slice is the cache's own and a caller must not write to it. It is
// safe to keep: a rebuild swaps in a new slice rather than overwriting this one.
func (c *eventLogCache) items(ctx context.Context, feedDir string) []FeedRecord {
	return c.itemsWithTTL(ctx, feedDir, 0)
}

// itemsWithTTL is items with an explicit listing TTL: 0 uses the cache's own
// scanTTL (eventScanTTL when unset).
//
// A cache shared between the tick and the board readers needs both bounds: the
// tick reuses one listing across a pass over many subjects (eventScanTTL), while
// a board read must see a newly written log promptly (FeedCache's 2 s).
func (c *eventLogCache) itemsWithTTL(
	ctx context.Context, feedDir string, ttl time.Duration,
) []FeedRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, listed, err := c.scan(ctx, feedDir, ttl)
	if err != nil {
		return []FeedRecord{}
	}
	if !listed && c.itemsComplete && c.merged != nil && !c.dirty {
		// The listing is the same one the last complete call refreshed, so every
		// entry's size and mtime are unchanged: nothing to refresh or rebuild.
		return c.merged
	}
	c.itemsComplete = false
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if ctx.Err() != nil {
			return c.snapshot()
		}
		if entry.IsDir || !strings.HasSuffix(entry.Name, ".events.jsonl") {
			continue
		}
		path := filepath.Join(feedDir, entry.Name)
		seen[path] = true
		c.refresh(path, entry.Size, entry.ModTime)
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
	c.itemsComplete = true
	return c.merged
}

// scan returns the feed directory listing, reusing one taken less than ttl ago
// (the cache's own scanTTL, or eventScanTTL when unset, for ttl 0) so a pass
// over many subjects lists the directory once.
func (c *eventLogCache) scan(
	ctx context.Context, feedDir string, ttl time.Duration,
) ([]bulkdir.Entry, bool, error) {
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	if ttl <= 0 {
		ttl = eventScanTTL
		if c.scanTTL > 0 {
			ttl = c.scanTTL
		}
	}
	if !c.scanAt.IsZero() && c.scanFeedDir == feedDir && now().Sub(c.scanAt) < ttl {
		return c.scanEntries, false, nil
	}
	entries, err := c.scanDir(ctx, feedDir)
	if err != nil {
		return nil, false, err
	}
	c.scanEntries = entries
	c.scanFeedDir = feedDir
	c.scanAt = now()
	return entries, true, nil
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
// An unchanged file is served from cache without being opened. A grown file
// folds only the bytes appended since its cached offset (advanceEventFold); any
// other change — a smaller size, the same size with a moved mtime, a changed
// fingerprint before the offset, or an unreadable file — is re-folded from byte
// zero, so an item a rewrite removed cannot survive.
func (c *eventLogCache) refresh(path string, size int64, modTime time.Time) {
	file, ok := c.files[path]
	if ok && file.size == size && file.modTime.Equal(modTime) {
		return
	}
	if !ok {
		file = &eventLogFile{}
	}
	if ok && size > file.size {
		if records, handled := advanceEventFold(file, path, size); handled {
			file.size, file.modTime = size, modTime
			if records == nil {
				// The appended bytes held no complete line yet: the previous fold
				// stands, and the file is not dirty.
				return
			}
			file.fresh, file.folded = records, true
			c.dirty = true
			return
		}
	}
	records := refoldEventLog(file, path)
	if records == nil {
		// Unreadable is treated exactly as disappeared: the entry is dropped and
		// its records are gone from the next rebuild. It is deliberately not the
		// zero-record fold below — a transient read error must not publish an
		// empty file.
		if ok {
			delete(c.files, path)
			c.dirty = true
		}
		return
	}
	// A changed file contributes fresh records; its indices stay stale until the
	// next rebuild recomputes them against the new merged slice. The struct is
	// mutated in place rather than replaced so a cancelled rebuild still finds
	// the previous indices exactly as they were.
	if !ok {
		c.files[path] = file
	}
	file.size, file.modTime = size, modTime
	file.fresh, file.folded = records, true
	c.dirty = true
}

// refoldEventLog folds path from byte zero into file's state and returns its
// records, or nil when the file cannot be read.
func refoldEventLog(file *eventLogFile, path string) []FeedRecord {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	cut := bytes.LastIndexByte(raw, '\n')
	opened := map[string]FeedRecord{}
	closed := map[string]bool{}
	offset := int64(0)
	if cut >= 0 {
		foldLines(raw[:cut+1], opened, closed)
		offset = int64(cut + 1)
	}
	start := offset - eventFoldFingerprint
	if start < 0 {
		start = 0
	}
	file.opened, file.closed = opened, closed
	file.offset = offset
	file.fingerprint = append([]byte(nil), raw[start:offset]...)
	return foldRecords(opened, closed)
}

// advanceEventFold folds the bytes appended since file's cached offset.
//
// handled=false means the cached fold cannot be extended — the bytes before the
// offset changed (a rewrite), the file shrank, or the read failed — and the
// caller re-folds from byte zero. A nil records with handled=true means the
// appended bytes held no complete line yet, so the previous fold stands.
func advanceEventFold(file *eventLogFile, path string, size int64) ([]FeedRecord, bool) {
	if file.opened == nil || size <= file.size || size < file.offset || file.offset < 0 {
		return nil, false
	}
	handle, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = handle.Close() }()
	current, fpOK := readEventFingerprint(handle, file.offset)
	if !fpOK || !bytes.Equal(current, file.fingerprint) {
		return nil, false
	}
	buf := make([]byte, size-file.offset)
	n, readErr := handle.ReadAt(buf, file.offset)
	if readErr != nil && readErr != io.EOF {
		return nil, false
	}
	if int64(n) != size-file.offset {
		return nil, false
	}
	cut := bytes.LastIndexByte(buf, '\n')
	if cut < 0 {
		return nil, true
	}
	newOffset := file.offset + int64(cut+1)
	fingerprint, fpOK := readEventFingerprint(handle, newOffset)
	if !fpOK {
		return nil, false
	}
	foldLines(buf[:cut+1], file.opened, file.closed)
	file.offset = newOffset
	file.fingerprint = fingerprint
	return foldRecords(file.opened, file.closed), true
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
			// Compacted at insert so the opened map the incremental cache keeps
			// across ticks retains no more Detail than the published records do;
			// foldRecords compacts again with the item's final state, and the
			// two compactions compose to the same record.
			opened[event.ItemID] = compactRecord(FeedRecord{
				SessionID: intern(event.SessionID),
				ItemID:    event.ItemID,
				Kind:      intern(event.Kind),
				Event:     intern(event.Event),
				Detail:    event.Detail,
				TS:        event.TS,
				Pane:      intern(string(event.Pane)),
			})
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
