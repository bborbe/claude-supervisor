// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

const (
	openI1  = `{"type":"open","item_id":"i1","session_id":"s1","kind":"permission","detail":"Allow?","ts":1700000000}`
	closeI1 = `{"type":"close","item_id":"i1","session_id":"s1","ts":1700000100}`
	openI2  = `{"type":"open","item_id":"i2","session_id":"s1","kind":"question","detail":"Which?","ts":1700000200}`
)

// appendTo appends text to path and moves its mtime forward, so a test never
// depends on the filesystem's mtime granularity to see a change.
func appendTo(path, text string, tick *time.Time) {
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	_, err = handle.WriteString(text)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(handle.Close()).To(gomega.Succeed())
	*tick = tick.Add(time.Second)
	gomega.Expect(os.Chtimes(path, *tick, *tick)).To(gomega.Succeed())
}

// rewrite replaces path's content and moves its mtime forward.
func rewrite(path, text string, tick *time.Time) {
	gomega.Expect(os.WriteFile(path, []byte(text), 0o600)).To(gomega.Succeed())
	*tick = tick.Add(time.Second)
	gomega.Expect(os.Chtimes(path, *tick, *tick)).To(gomega.Succeed())
}

// statesByID maps each folded record's item id to its state.
func statesByID(records []FeedRecord) map[string]string {
	out := make(map[string]string, len(records))
	for _, rec := range records {
		out[rec.ItemID] = rec.State
	}
	return out
}

// cancelAfterDone closes its Done channel on the nth call to Done, so a rebuild
// can be cancelled at a deterministic point mid-flight instead of racing a
// wall-clock delay.
type cancelAfterDone struct {
	context.Context
	remaining int
	ch        chan struct{}
	once      sync.Once
}

func newCancelAfterDone(remaining int) *cancelAfterDone {
	return &cancelAfterDone{Context: context.Background(), remaining: remaining, ch: make(chan struct{})}
}

func (c *cancelAfterDone) Done() <-chan struct{} {
	c.remaining--
	if c.remaining <= 0 {
		c.once.Do(func() { close(c.ch) })
	}
	return c.ch
}

func (c *cancelAfterDone) Err() error {
	select {
	case <-c.ch:
		return context.Canceled
	default:
		return nil
	}
}

var _ = ginkgo.Describe("eventLogCache", func() {
	var (
		ctx   context.Context
		dir   string
		path  string
		tick  time.Time
		cache *eventLogCache
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		path = filepath.Join(dir, "s1.events.jsonl")
		tick = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
		cache = newEventLogCache()
		// The listing TTL is exercised by its own spec; these specs mutate files
		// between reads and expect each read to re-list, so every clock reading
		// here is one full TTL after the previous one.
		clock := tick
		cache.now = func() time.Time {
			clock = clock.Add(eventScanTTL)
			return clock
		}
	})

	ginkgo.It("answers exactly what a full fold answers", func() {
		appendTo(path, openI1+"\n"+openI2+"\n"+closeI1+"\n{not json\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
	})

	ginkgo.It("materialises the fold once while nothing changed", func() {
		appendTo(path, openI1+"\n"+openI2+"\n", &tick)
		first := cache.items(ctx, dir)
		gomega.Expect(first).NotTo(gomega.BeEmpty())

		// A second read with no file change must hand back the same slice, not
		// rebuild ~160 k records for the next subject.
		second := cache.items(ctx, dir)
		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(&second[0]).To(gomega.BeIdenticalTo(&first[0]))

		// A change must rebuild it, so the saving never outlives the data.
		appendTo(path, closeI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(
			gomega.Equal(map[string]string{"i1": "answered", "i2": "open"}))
	})

	ginkgo.It("never serves one feed directory's cached listing to another", func() {
		other := ginkgo.GinkgoT().TempDir()
		otherPath := filepath.Join(other, "s2.events.jsonl")
		appendTo(path, openI1+"\n", &tick)
		appendTo(otherPath, openI2+"\n", &tick)
		fixed := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
		cache.now = func() time.Time { return fixed }

		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))
		gomega.Expect(statesByID(cache.items(ctx, other))).To(gomega.Equal(map[string]string{"i2": "open"}))
	})

	ginkgo.It("folds an appended close line on top, so the item is answered", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))

		appendTo(path, closeI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "answered"}))
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
	})

	ginkgo.It("re-folds a rewritten file from zero instead of keeping the old items", func() {
		appendTo(path, openI1+"\n"+closeI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.HaveKey("i1"))

		// Shorter than before: the shape the attention watcher's prune leaves.
		rewrite(path, openI2+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i2": "open"}))
	})

	ginkgo.It("re-folds a rewrite that grew past the old size", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.HaveKey("i1"))

		// Longer than before, and the byte before the old offset is no newline.
		rewrite(path, openI2+" "+openI2+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).NotTo(gomega.HaveKey("i1"))
	})

	ginkgo.It("leaves an incomplete trailing line unfolded until its newline lands", func() {
		appendTo(path, openI1+"\n"+openI2, &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))

		appendTo(path, "\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{
			"i1": "open", "i2": "open",
		}))
	})

	ginkgo.It("folds a line completed across several appends", func() {
		half := len(openI1) / 2
		appendTo(path, openI1[:half], &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.BeEmpty())
		appendTo(path, openI1[half:]+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))
		// A second partial line in the same file does not disturb the first.
		appendTo(path, openI2[:10], &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))
		appendTo(path, openI2[10:]+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{
			"i1": "open", "i2": "open",
		}))
	})

	ginkgo.It("matches a full fold after each append of a multi-tick sequence", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		appendTo(path, closeI1+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		appendTo(path, openI2+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		// The appended close clears the open gate's Detail exactly as a full fold.
		recs := cache.items(ctx, dir)
		byID := map[string]FeedRecord{}
		for _, rec := range recs {
			byID[rec.ItemID] = rec
		}
		gomega.Expect(byID["i1"].State).To(gomega.Equal("answered"))
		gomega.Expect(byID["i1"].Detail).To(gomega.BeEmpty())
		gomega.Expect(byID["i2"].Detail).To(gomega.Equal("Which?"))
	})

	ginkgo.It("re-folds a same-size rewrite whose mtime moved", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))
		// Same byte length, different item id.
		sameSize := `{"type":"open","item_id":"i9","session_id":"s1","kind":"permission","detail":"Allow?","ts":1700000000}`
		gomega.Expect(len(sameSize)).To(gomega.Equal(len(openI1)))
		rewrite(path, sameSize+"\n", &tick)
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i9": "open"}))
	})

	ginkgo.It("drops a deleted file's items", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(1))

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(cache.items(ctx, dir)).To(gomega.BeEmpty())
		gomega.Expect(cache.files).To(gomega.BeEmpty())
	})

	ginkgo.It("serves an unchanged file from cache without opening it", func() {
		appendTo(path, openI1+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(1))

		// Unreadable now, same size and mtime: only a cache that never re-opens
		// an unchanged file still answers.
		gomega.Expect(os.Chmod(path, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(path, 0o600) }()
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i1": "open"}))
		gomega.Expect(logItems(dir)).To(gomega.BeEmpty())
	})

	ginkgo.It("returns a full fold's item set after the file is rewritten shorter", func() {
		appendTo(path, openI1+"\n"+openI2+"\n"+closeI1+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))

		rewrite(path, openI2+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		gomega.Expect(statesByID(cache.items(ctx, dir))).To(gomega.Equal(map[string]string{"i2": "open"}))
	})

	ginkgo.It("returns a full fold's item set after the file is pruned", func() {
		appendTo(path, openI1+"\n"+openI2+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		gomega.Expect(cache.items(ctx, dir)).To(gomega.BeEmpty())
	})

	ginkgo.It("drops Detail for a record no consumer renders, and keeps it for a gate", func() {
		// i1 is a permission gate (rendered) and stays open; i3 is a notification
		// that is answered — no consumer reads its Detail.
		appendTo(path, openI1+"\n"+
			`{"type":"open","item_id":"i3","session_id":"s2","kind":"notification","detail":"a long payload no consumer renders","ts":1700000300}`+"\n"+
			`{"type":"close","item_id":"i3","session_id":"s2","ts":1700000400}`+"\n", &tick)
		byID := map[string]FeedRecord{}
		for _, rec := range cache.items(ctx, dir) {
			byID[rec.ItemID] = rec
		}
		gomega.Expect(byID["i1"].Detail).To(gomega.Equal("Allow?"))
		gomega.Expect(byID["i3"].State).To(gomega.Equal("answered"))
		gomega.Expect(byID["i3"].Detail).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a Stop record's Detail so IsExternalWait still reads it", func() {
		appendTo(path, `{"type":"open","item_id":"s1","session_id":"s1","kind":"status","event":"Stop","detail":"⏰ Ends: CI","ts":1700000500}`+"\n", &tick)
		recs := cache.items(ctx, dir)
		gomega.Expect(recs).To(gomega.HaveLen(1))
		gomega.Expect(IsExternalWait(recs[0])).To(gomega.BeTrue())
	})

	ginkgo.It("caches an empty log instead of re-folding it every pass", func() {
		gomega.Expect(os.WriteFile(path, nil, 0o600)).To(gomega.Succeed())
		gomega.Expect(cache.items(ctx, dir)).To(gomega.BeEmpty())
		gomega.Expect(cache.files).To(gomega.HaveKey(path))

		// Unreadable now, same size and mtime: only a cached empty fold answers.
		gomega.Expect(os.Chmod(path, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(path, 0o600) }()
		gomega.Expect(cache.items(ctx, dir)).To(gomega.BeEmpty())
	})

	ginkgo.It("strips Detail from an answered gate and leaves IsOpenGate false", func() {
		appendTo(path, openI1+"\n"+closeI1+"\n", &tick)
		recs := cache.items(ctx, dir)
		gomega.Expect(recs).To(gomega.HaveLen(1))
		gomega.Expect(recs[0].Detail).To(gomega.BeEmpty())
		gomega.Expect(IsOpenGate(context.Background(), recs[0], GateContext{})).To(gomega.BeFalse())
	})

	ginkgo.It("keeps Detail on an open gate whose Detail carries the later exemption", func() {
		appendTo(path, `{"type":"open","item_id":"i9","session_id":"s1","kind":"question","detail":"later (on CI)","ts":1700000600}`+"\n", &tick)
		recs := cache.items(ctx, dir)
		gomega.Expect(recs).To(gomega.HaveLen(1))
		gomega.Expect(recs[0].Detail).To(gomega.Equal("later (on CI)"))
		gomega.Expect(IsOpenGate(context.Background(), recs[0], GateContext{})).To(gomega.BeFalse())
	})

	ginkgo.It("keeps Detail on an idle record", func() {
		appendTo(path, `{"type":"open","item_id":"i8","session_id":"s1","kind":"idle","detail":"idle marker","ts":1700000700}`+"\n", &tick)
		recs := cache.items(ctx, dir)
		gomega.Expect(recs).To(gomega.HaveLen(1))
		gomega.Expect(recs[0].Detail).To(gomega.Equal("idle marker"))
	})

	ginkgo.It("keeps interleaved item ids across a rebuild where one file changed", func() {
		// File A emits a and c; file B emits b. Globally sorted, A's records are
		// not contiguous, so an offset-and-count scheme would corrupt B's records.
		pathA := filepath.Join(dir, "a.events.jsonl")
		pathB := filepath.Join(dir, "b.events.jsonl")
		openA := `{"type":"open","item_id":"a","session_id":"s1","kind":"permission","detail":"A?","ts":1700000000}`
		closeA := `{"type":"close","item_id":"a","session_id":"s1","ts":1700000100}`
		openB := `{"type":"open","item_id":"b","session_id":"s1","kind":"question","detail":"B?","ts":1700000200}`
		openC := `{"type":"open","item_id":"c","session_id":"s1","kind":"permission","detail":"C?","ts":1700000300}`
		appendTo(pathA, openA+"\n"+openC+"\n", &tick)
		appendTo(pathB, openB+"\n", &tick)

		gomega.Expect(cache.items(ctx, dir)).To(gomega.Equal(logItems(dir)))
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(3))

		// Only A changes; B is served from its indices in the previous slice.
		appendTo(pathA, closeA+"\n", &tick)
		got := cache.items(ctx, dir)
		gomega.Expect(got).To(gomega.Equal(logItems(dir)))
		gomega.Expect(statesByID(got)).To(gomega.Equal(map[string]string{
			"a": "answered", "b": "open", "c": "open",
		}))
	})

	ginkgo.It("drops a zero-record file's previous entries while another stays", func() {
		pathA := filepath.Join(dir, "a.events.jsonl")
		pathB := filepath.Join(dir, "b.events.jsonl")
		openA := `{"type":"open","item_id":"a","session_id":"s1","kind":"permission","detail":"A?","ts":1700000000}`
		openB := `{"type":"open","item_id":"b","session_id":"s1","kind":"question","detail":"B?","ts":1700000200}`
		appendTo(pathA, openA+"\n", &tick)
		appendTo(pathB, openB+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(2))

		// A folds to zero records (an empty file, not an unreadable one). Its
		// stale indices must not survive; B must be untouched.
		rewrite(pathA, "", &tick)
		got := cache.items(ctx, dir)
		gomega.Expect(statesByID(got)).To(gomega.Equal(map[string]string{"b": "open"}))
		gomega.Expect(got).To(gomega.Equal(logItems(dir)))
	})

	ginkgo.It("drops a removed file's entries and leaves the other file's intact", func() {
		pathA := filepath.Join(dir, "a.events.jsonl")
		pathB := filepath.Join(dir, "b.events.jsonl")
		openA := `{"type":"open","item_id":"a","session_id":"s1","kind":"permission","detail":"A?","ts":1700000000}`
		openB := `{"type":"open","item_id":"b","session_id":"s1","kind":"question","detail":"B?","ts":1700000200}`
		appendTo(pathA, openA+"\n", &tick)
		appendTo(pathB, openB+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(2))

		gomega.Expect(os.Remove(pathA)).To(gomega.Succeed())
		got := cache.items(ctx, dir)
		gomega.Expect(statesByID(got)).To(gomega.Equal(map[string]string{"b": "open"}))
		gomega.Expect(got).To(gomega.Equal(logItems(dir)))
	})

	ginkgo.It("leaves merged, every file's indices and dirty untouched when cancelled mid-rebuild", func() {
		pathA := filepath.Join(dir, "a.events.jsonl")
		pathB := filepath.Join(dir, "b.events.jsonl")
		openA := `{"type":"open","item_id":"a","session_id":"s1","kind":"permission","detail":"A?","ts":1700000000}`
		openB := `{"type":"open","item_id":"b","session_id":"s1","kind":"question","detail":"B?","ts":1700000200}`
		appendTo(pathA, openA+"\n", &tick)
		appendTo(pathB, openB+"\n", &tick)
		gomega.Expect(cache.items(ctx, dir)).To(gomega.HaveLen(2))

		// Fold A again so the cache is dirty and A carries fresh records, then
		// cancel the rebuild part-way through.
		appendTo(pathA, `{"type":"close","item_id":"a","session_id":"s1","ts":1700000100}`+"\n", &tick)
		info, err := os.Stat(pathA)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cache.refresh(pathA, info.Size(), info.ModTime())
		gomega.Expect(cache.dirty).To(gomega.BeTrue())

		prevMerged := cache.merged
		prevIdxA := append([]int32(nil), cache.files[pathA].indices...)
		prevIdxB := append([]int32(nil), cache.files[pathB].indices...)

		// Two files: Done is called twice counting and once assembling, so the
		// third call cancels the rebuild before anything is published.
		cache.rebuild(newCancelAfterDone(3))

		gomega.Expect(&cache.merged[0]).To(gomega.BeIdenticalTo(&prevMerged[0]))
		gomega.Expect(cache.files[pathA].indices).To(gomega.Equal(prevIdxA))
		gomega.Expect(cache.files[pathB].indices).To(gomega.Equal(prevIdxB))
		gomega.Expect(cache.dirty).To(gomega.BeTrue())

		// The next read rebuilds from that consistent state.
		got := cache.items(context.Background(), dir)
		gomega.Expect(got).To(gomega.Equal(logItems(dir)))
		gomega.Expect(statesByID(got)).To(gomega.Equal(map[string]string{"a": "answered", "b": "open"}))
		gomega.Expect(cache.dirty).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("TickRunner event-log snapshot", func() {
	ginkgo.It("lists the feed directory once for a pass over many subjects", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cfg := Config{
			Vault:            filepath.Join("..", "..", "testdata", "sweepgate", "vault"),
			Subject:          "Parity Topic",
			StateDir:         filepath.Join(dir, "state"),
			SettledDir:       filepath.Join(dir, "settled"),
			FeedDir:          filepath.Join(dir, "feed"),
			HoldsPath:        filepath.Join(dir, "holds.json"),
			PredispatchDir:   filepath.Join(dir, "predispatch"),
			WorkerManagerDir: filepath.Join(dir, "worker-manager"),
			RegistryDir:      filepath.Join(dir, "sessions"),
			HeartbeatDir:     filepath.Join(dir, "heartbeat"),
			ToolMarkerDir:    filepath.Join(dir, "tools"),
			TranscriptDir:    filepath.Join(dir, "projects"),
			StoreURL:         "http://127.0.0.1:1",
			Now:              fixedClock(),
			ReadTimeout:      2 * time.Second,
			Logf:             func(string, ...any) {},
		}
		gomega.Expect(os.MkdirAll(cfg.FeedDir, 0o700)).To(gomega.Succeed())
		listings := 0
		clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		cache := newEventLogCache()
		cache.now = func() time.Time { return clock }
		cache.scanDir = func(ctx context.Context, name string) ([]bulkdir.Entry, error) {
			if name == cfg.FeedDir {
				listings++
			}
			return bulkdir.ScanDir(ctx, name)
		}
		runner := &TickRunner{Configs: []Config{cfg}, events: cache}

		subjects := 3
		for range subjects {
			runner.tickSubject(context.Background(), cfg, nil)
		}
		gomega.Expect(listings).To(gomega.Equal(1), "subjects of one pass share the listing")

		// A pass longer than the old 10 s bound still shares the one listing.
		clock = clock.Add(30 * time.Second)
		runner.tickSubject(context.Background(), cfg, nil)
		gomega.Expect(listings).To(gomega.Equal(1), "a 30 s pass keeps the same listing")

		clock = clock.Add(eventScanTTL)
		runner.tickSubject(context.Background(), cfg, nil)
		gomega.Expect(listings).To(gomega.Equal(2), "the TTL expiring re-lists the directory")
	})

	ginkgo.It("honours the caller's listing bound on a shared fold", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.events.jsonl")
		tick := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
		appendTo(path, openI1+"\n", &tick)

		clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		cache := newEventLogCache()
		cache.scanTTL = 2 * time.Second // as FeedCache sets it
		cache.now = func() time.Time { return clock }
		listings := 0
		cache.scanDir = func(ctx context.Context, name string) ([]bulkdir.Entry, error) {
			if name == dir {
				listings++
			}
			return bulkdir.ScanDir(ctx, name)
		}

		gomega.Expect(cache.itemsWithTTL(context.Background(), dir, eventScanTTL)).To(gomega.HaveLen(1))
		clock = clock.Add(30 * time.Second)
		gomega.Expect(cache.itemsWithTTL(context.Background(), dir, eventScanTTL)).To(gomega.HaveLen(1))
		gomega.Expect(listings).To(gomega.Equal(1), "the tick's bound keeps one listing")

		clock = clock.Add(3 * time.Second)
		gomega.Expect(cache.items(context.Background(), dir)).To(gomega.HaveLen(1))
		gomega.Expect(listings).To(gomega.Equal(2), "the board reader's 2 s bound re-lists the same fold")
	})

	ginkgo.It("gives the production runner the shared feed cache", func() {
		runner, err := NewTickRunner(Config{})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.(*TickRunner).events).To(gomega.BeIdenticalTo(sharedFeedCache.cache))
	})

	ginkgo.It("hands ReadFeed and OpenCards the snapshot, not a fresh read", func() {
		dir := ginkgo.GinkgoT().TempDir() // empty: a fresh read finds nothing
		cfg := Config{FeedDir: dir, StoreURL: "http://127.0.0.1:1"}
		cfg.events = &eventSnapshot{records: []FeedRecord{{
			SessionID: "s1", ItemID: "i1", Kind: "permission", Detail: "Allow?",
			TS: 1700000000, State: "open",
		}}}

		feed, err := ReadFeed(context.Background(), cfg, fixedNow)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(feed).To(gomega.HaveKey("s1"))

		cards, err := OpenCards(context.Background(), cfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cards).To(gomega.ContainElement(gomega.HaveField("ItemID", "i1")))
	})

	ginkgo.It("reports an item opened, then closed, across three ticks", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.events.jsonl")
		tick := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
		cfg := Config{FeedDir: dir, StoreURL: "http://127.0.0.1:1"}
		clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		runner := &TickRunner{}
		runner.events = newEventLogCache()
		runner.events.now = func() time.Time { return clock }
		read := func() map[string]FeedRecord {
			cfg.events = runner.eventSnapshotFor(context.Background(), dir)
			feed, err := ReadFeed(context.Background(), cfg, fixedNow)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			clock = clock.Add(eventScanTTL)
			return feed
		}

		gomega.Expect(read()).To(gomega.BeEmpty())

		appendTo(path, openI1+"\n", &tick)
		feed := read()
		gomega.Expect(feed).To(gomega.HaveKey("s1"))
		gomega.Expect(IsOpenGate(context.Background(), feed["s1"], GateContext{})).To(gomega.BeTrue())

		appendTo(path, closeI1+"\n", &tick)
		feed = read()
		gomega.Expect(IsOpenGate(context.Background(), feed["s1"], GateContext{})).To(gomega.BeFalse())
	})
})
