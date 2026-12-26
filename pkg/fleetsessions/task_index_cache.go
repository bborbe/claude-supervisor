// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TaskIndexCache memoises BuildTaskIndex while the pages it walked are unchanged
// and re-reads only the pages that changed.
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
// A page's (path, name, size, mtime) quadruple is the entry key: unchanged
// quadruples mean an unchanged page, so a refresh reads only the pages that were
// added or written and drops the ones that vanished, instead of re-reading the
// whole vault (measured 2026-12-17 on v0.531.0: ~29 700 pages, 402 MB,
// ~900 MB allocated per full rebuild, one every ~35 s while the vault is written).
// The listing and the rebuild come from ONE page list, so a vault-api failure or
// a context deadline cannot leave an index built from a different enumeration.
type TaskIndexCache struct {
	// gate is a one-slot channel rather than a sync.Mutex so a caller waiting
	// on another caller's rebuild can still give up when its context ends.
	gate    chan struct{}
	entries map[string]cachedPage
	index   Index
	built   bool
	// rebuilds counts how many times the index was rebuilt from the page list,
	// for /debug/task-index so a refresh can be proven to have happened.
	rebuilds atomic.Int64
	// Shared, when set, is the flagged tick's published vault-api index. A
	// single-session lookup answers from it without listing the page directories
	// when the snapshot is fresh and the page is unchanged since its read; every
	// miss or stale page falls back to the walk, so a task created or re-stamped
	// since the last refresh is still found.
	Shared *pkg.SharedIndexSnapshot
	// Config is the walk configuration TaskOf falls back to. The zero value
	// resolves the operator's own vault root.
	Config Config
	// IndexCachePath is the persisted fingerprint cache the rebuild is seeded
	// from and written back to, so a page unchanged since the last rebuild is
	// not opened again after a daemon restart (the in-memory entries do not
	// survive a restart; the first rebuild reads every page — 20,092 pages on
	// this machine, 15.21 s CPU in the v0.602.0 300 s profile). Empty disables
	// persistence (tests, one-shot callers); the daemon sets
	// DefaultTaskIndexCachePath(). It is a separate file from the TaskStamps
	// cache because that cache carries no parsed page state.
	IndexCachePath string
	// now is the clock the shared snapshot age is read with; nil means time.Now.
	now func() time.Time

	// persisted is the fingerprint cache loaded from IndexCachePath on the
	// first rebuild; nil until loaded.
	persisted map[string]taskIndexCacheEntry
}

// TaskRef is the pair a task page's lookup answers: the page's title and its
// absolute path. It is deliberately narrower than TaskMeta — the shared index
// snapshot carries no body-derived state (OpenBoxes) and its projection carries
// no `phase`, so a fast path returning TaskMeta would disagree with the walk on
// those fields. The answer-tier resolver reads only Title and Path.
type TaskRef struct {
	Title string
	Path  string
}

// TaskOf returns one session's task page reference without building the whole
// index when the shared snapshot can answer it.
//
// A fresh snapshot holds the page when the session was stamped before its read
// and the page has not changed since (mtime not after the snapshot's read time).
// Anything else — no snapshot, no matching row, more than one matching row, a
// page that moved or changed — falls back to Index, which lists and re-reads
// the changed pages, so the answer never comes from a stale page.
func (c *TaskIndexCache) TaskOf(ctx context.Context, sessionID string) (TaskRef, bool) {
	task, ok, _ := c.TaskOfChecked(ctx, sessionID)
	return task, ok
}

// TaskOfChecked is TaskOf with a read-failure report: a non-empty reason means
// the page listing was incomplete or cut short, so a missing entry must be read
// as "could not tell", never as "this session has no task page".
func (c *TaskIndexCache) TaskOfChecked(
	ctx context.Context,
	sessionID string,
) (TaskRef, bool, string) {
	if task, ok := c.sharedTask(sessionID); ok {
		return task, true, ""
	}
	index, failure := c.IndexChecked(ctx, c.Config)
	if failure != "" {
		return TaskRef{}, false, failure
	}
	meta, ok := index.Meta[sessionID]
	return TaskRef{Title: meta.Title, Path: meta.Path}, ok, ""
}

// sharedTask answers sessionID from the shared snapshot when it can prove the
// page is current.
func (c *TaskIndexCache) sharedTask(sessionID string) (TaskRef, bool) {
	if c == nil || c.Shared == nil || sessionID == "" {
		return TaskRef{}, false
	}
	index, _, at, ok := c.Shared.Load(pkg.DefaultSharedIndexSnapshotMaxAge, c.clock())
	if !ok {
		return TaskRef{}, false
	}
	var matched *pkg.IndexRow
	for i := range index["task"] {
		if index["task"][i].SessionID != sessionID {
			continue
		}
		if matched != nil {
			// Two pages claim the session; the walk's first-wins order decides,
			// so let it.
			return TaskRef{}, false
		}
		matched = &index["task"][i]
	}
	if matched == nil || matched.Path == "" || matched.Vault == "" {
		return TaskRef{}, false
	}
	path := filepath.Join(obsidianDir(c.Config.ObsidianDir), matched.Vault, matched.Path)
	info, err := os.Stat(path)
	if err != nil || info.ModTime().After(at) {
		// The page changed after the snapshot's read — a freshly stamped or
		// edited page. Verify THIS one page instead of walking every vault page
		// directory: the walk lists all 20,092 task and goal pages and cost
		// 0.58 s of a 300 s profile when the answer-tier lookup fell through to
		// it. A page that no longer carries this session's stamp, or cannot be
		// read, still falls back to the walk.
		if err == nil && pageStampedFor(path, sessionID) {
			// The snapshot's title may predate the edit; the page's filename is
			// what the walk names the page by.
			return TaskRef{Title: strings.TrimSuffix(filepath.Base(path), ".md"), Path: path}, true
		}
		return TaskRef{}, false
	}
	return TaskRef{Title: taskPageTitle(path, matched.Title), Path: path}, true
}

// pageStampedFor reports whether the page at path carries sessionID's stamp.
func pageStampedFor(path, sessionID string) bool {
	got, _, stamped, readErr := readStamped(path)
	return !readErr && stamped && got == sessionID
}

// taskPageTitle is the page's title: the snapshot row's title when it names one,
// else the filename without `.md`, as the walk names it.
func taskPageTitle(path, snapshotTitle string) string {
	if snapshotTitle != "" {
		return snapshotTitle
	}
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

// clock reads the injected clock, defaulting to the wall clock.
func (c *TaskIndexCache) clock() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

// cachedPage is one page's parsed state keyed by its (name, size, mtime). A
// page whose bytes change without a stat change keeps its old entry — the same
// blind spot the previous whole-set fingerprint had.
type cachedPage struct {
	name       string
	size       int64
	modTime    time.Time
	sessionID  string
	stamped    bool
	readFailed bool
	state      pageState
}

// NewTaskIndexCache builds an empty cache.
func NewTaskIndexCache() *TaskIndexCache {
	c := &TaskIndexCache{
		gate:    make(chan struct{}, 1),
		entries: map[string]cachedPage{},
	}
	c.gate <- struct{}{}
	return c
}

// Rebuilds returns how many times the index was rebuilt from the page list.
func (c *TaskIndexCache) Rebuilds() int64 {
	if c == nil {
		return 0
	}
	return c.rebuilds.Load()
}

// Index returns the task index, rebuilding it only when a page changed, was
// added or was removed since the last build.
//
// Concurrent callers serialise on the build: the walk is allocation-heavy, and
// two probes arriving together must not double it. A caller whose context ends
// while it waits returns an empty index instead of blocking past its deadline.
//
// A rebuild that has started runs to completion and publishes, ignoring the
// caller's deadline: a cold rebuild reads every stamped page (~15 s on the
// operator's machine, measured 2026-12-17) and the answer-tier probe's 10 s
// deadline would otherwise cancel it before it published, leaving the cache
// cold forever and every probe timing out. The added or changed pages are read
// in parallel so the cold rebuild finishes inside the probe deadline.
func (c *TaskIndexCache) Index(ctx context.Context, cfg Config) Index {
	index, _ := c.IndexChecked(ctx, cfg)
	return index
}

// IndexChecked is Index with a read-failure report: a non-empty reason means
// the page listing was incomplete or cut short, or a page could not be read, so
// the index it returns must be read as "could not tell", never as "no session
// has a task page".
func (c *TaskIndexCache) IndexChecked(ctx context.Context, cfg Config) (Index, string) {
	select {
	case <-ctx.Done():
		return emptyIndex(), "the task index read was cut short by the deadline"
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	pages, complete := listPageFilesChecked(ctx, cfg)
	if ctx.Err() != nil {
		// A listing cut short must not be cached as the whole vault set: its
		// entries would match only themselves, and the next call would trust them.
		return emptyIndex(), "the task page listing could not be read completely"
	}
	if c.built && complete && c.matches(pages) {
		return c.index, ""
	}
	if c.persisted == nil {
		c.persisted = loadTaskIndexCache(c.IndexCachePath)
	}
	entries, readsOK, opened := c.readEntries(pages)
	next := make(map[string]cachedPage, len(pages))
	index := Index{
		Titles:    map[string][]string{},
		TitleDirs: map[string]map[string]bool{},
		Meta:      map[string]TaskMeta{},
	}
	for i, file := range pages {
		entry := entries[i]
		if entry.readFailed {
			// Do not cache a failed read: the next call re-reads the page instead of
			// trusting a miss that may be a read error.
			continue
		}
		next[file.path] = entry
		if !entry.stamped {
			continue
		}
		title := strings.TrimSuffix(file.name, ".md")
		index.Titles[entry.sessionID] = append(index.Titles[entry.sessionID], title)
		addTitleDir(index.TitleDirs, title, file.path)
		if _, seen := index.Meta[entry.sessionID]; seen {
			continue
		}
		index.Meta[entry.sessionID] = TaskMeta{
			Title:     title,
			Path:      file.path,
			Status:    entry.state.Status,
			Phase:     entry.state.Phase,
			OpenBoxes: entry.state.OpenBoxes,
			DeferDate: entry.state.DeferDate,
		}
	}
	c.entries = next
	c.index = index
	c.built = true
	c.rebuilds.Add(1)
	if c.IndexCachePath != "" && (opened > 0 || len(c.persisted) != len(next)) {
		persisted := make(map[string]taskIndexCacheEntry, len(next))
		for path, entry := range next {
			persisted[path] = taskIndexCacheEntry{
				Size:      entry.size,
				ModTime:   entry.modTime.UnixNano(),
				SessionID: entry.sessionID,
				Stamped:   entry.stamped,
				Status:    entry.state.Status,
				Phase:     entry.state.Phase,
				OpenBoxes: entry.state.OpenBoxes,
				DeferDate: entry.state.DeferDate,
			}
		}
		saveTaskIndexCache(c.IndexCachePath, persisted)
		c.persisted = persisted
	}
	if !complete {
		// The readable vaults are kept for the non-checked callers, and the checked
		// caller is told the listing was incomplete so it answers cannot-tell
		// instead of trusting the gap.
		return index, "the task page listing could not be read completely"
	}
	if !readsOK {
		// A page that could not be read is not "no stamp": the index is published
		// for the non-checked callers, and the checked caller is told the read was
		// incomplete so it answers cannot-tell instead of trusting the gap.
		return index, "a task page could not be read"
	}
	return index, ""
}

// readEntries returns one cached entry per listed page, in page order, whether
// every changed page was read without error, and how many pages were opened.
// Pages already cached in memory under the same (name, size, mtime) are reused;
// a page the in-memory cache does not know (a cold rebuild) is answered from the
// persisted fingerprint cache when its size and mtime match, so an unchanged
// page is not opened again after a daemon restart; the added or changed pages
// are read in parallel by up to rebuildWorkers goroutines.
func (c *TaskIndexCache) readEntries(pages []pageFile) ([]cachedPage, bool, int) {
	entries := make([]cachedPage, len(pages))
	pending := make([]int, 0, len(pages))
	for i, file := range pages {
		entry, ok := c.entries[file.path]
		if ok && entry.name == file.name && entry.size == file.size && entry.modTime.Equal(file.modTime) {
			entries[i] = entry
			continue
		}
		if seeded, ok := c.persisted[file.path]; ok &&
			seeded.Size == file.size && seeded.ModTime == file.modTime.UnixNano() {
			entries[i] = cachedPage{
				name:      file.name,
				size:      file.size,
				modTime:   file.modTime,
				sessionID: seeded.SessionID,
				stamped:   seeded.Stamped,
				state: pageState{
					Status:    seeded.Status,
					Phase:     seeded.Phase,
					OpenBoxes: seeded.OpenBoxes,
					DeferDate: seeded.DeferDate,
				},
			}
			continue
		}
		pending = append(pending, i)
	}
	if len(pending) == 0 {
		return entries, true, 0
	}
	workers := min(runtime.GOMAXPROCS(0), rebuildWorkers, len(pending))
	jobs := make(chan int)
	var wg sync.WaitGroup
	var failed atomic.Bool
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				file := pages[i]
				sessionID, state, stamped, readErr := readStamped(file.path)
				entries[i] = cachedPage{
					name:       file.name,
					size:       file.size,
					modTime:    file.modTime,
					sessionID:  sessionID,
					stamped:    stamped,
					readFailed: readErr,
					state:      state,
				}
				if readErr {
					failed.Store(true)
				}
			}
		}()
	}
	for _, i := range pending {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return entries, !failed.Load(), len(pending)
}

// rebuildWorkers caps the parallel page reads of one rebuild.
const rebuildWorkers = 16

// matches reports whether every listed page is already cached under the same
// (name, size, mtime) and no cached page has vanished from the listing.
func (c *TaskIndexCache) matches(pages []pageFile) bool {
	if len(pages) != len(c.entries) {
		return false
	}
	for _, file := range pages {
		entry, ok := c.entries[file.path]
		if !ok || entry.name != file.name || entry.size != file.size || !entry.modTime.Equal(file.modTime) {
			return false
		}
	}
	return true
}

// emptyIndex is the index an ended context returns.
func emptyIndex() Index {
	return Index{Titles: map[string][]string{}, Meta: map[string]TaskMeta{}}
}
