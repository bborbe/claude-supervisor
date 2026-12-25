// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// wallNow is the current wall-clock time through libtime (the repository's
// clock type) for cache freshness stamps, which must be comparable with the
// filesystem's mtimes.
func wallNow() time.Time {
	return libtime.NewCurrentDateTime().Now().Time()
}

// closerCacheLimit bounds the closer cache; a full cache is dropped rather than
// grown without limit.
const closerCacheLimit = 4096

// closerCacheEntry is one session event file's last-closer text plus the stat
// facts it was read under.
type closerCacheEntry struct {
	size    int64
	modTime time.Time
	// readAt is when the text was read. The entry is served only while modTime is
	// strictly older than readAt: a write in the same filesystem timestamp tick
	// as the read cannot be told apart from no change, so the file is re-read.
	readAt time.Time
	text   string
	// state is the incremental tail parse for the daemon path; nil when the
	// entry was written through the injected lastCloser reader.
	state *closerTailState
	// info is the file the entry was read from, for the same-file check.
	info os.FileInfo
}

// cachedLastCloser returns the session's last closer text, serving an unchanged
// event file from the tick's cache and extending a changed one incrementally.
//
// Measured 2026-12-21 on the 240 s profile of v0.571.3: lastCloserText was
// 0.14 s of the 1.14 s FlaggedTick.Run over three ticks — the same session
// event files were tail-read on every tick. Caching the text by size and mtime
// cut unchanged files out, but an active session appends ~10-30 KB a minute, so
// every tick re-read the whole 256 KB tail and re-parsed its ~700-830 lines
// (measured on the 300 s profile of v0.576.1: 0.05 s of the 0.17 s
// FlaggedTick.Run). The incremental state reads only the appended bytes.
//
// A missing or unreadable file still answers "" exactly as LastCloser did.
func (t *FlaggedTick) cachedLastCloser(path string) string {
	t.closerMu.Lock()
	if t.closerMemo != nil {
		if text, ok := t.closerMemo[path]; ok {
			t.closerMu.Unlock()
			return text
		}
	}
	t.closerMu.Unlock()
	text := t.cachedLastCloserRead(path)
	t.closerMu.Lock()
	if t.closerMemo != nil {
		t.closerMemo[path] = text
	}
	t.closerMu.Unlock()
	return text
}

// cachedLastCloserRead is cachedLastCloser without the tick-local memo.
func (t *FlaggedTick) cachedLastCloserRead(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	t.closerMu.Lock()
	entry, ok := t.closers[path]
	if ok && entry.size == info.Size() && entry.modTime.Equal(info.ModTime()) &&
		entry.modTime.Before(entry.readAt) {
		text := entry.text
		t.closerMu.Unlock()
		return text
	}
	t.closerMu.Unlock()
	if t.lastCloser != nil {
		return t.storeInjectedCloser(path, info)
	}
	return t.refreshCloserEntry(path, info, entry, ok)
}

// storeInjectedCloser runs the test's lastCloser reader and caches its answer.
func (t *FlaggedTick) storeInjectedCloser(path string, info os.FileInfo) string {
	text, readable := t.lastCloser(path)
	if !readable {
		// An unreadable file is not cached: a transient read error must not be
		// served until the file's mtime moves.
		return ""
	}
	t.storeCloserEntry(path, closerCacheEntry{
		size:    info.Size(),
		modTime: info.ModTime(),
		readAt:  wallNow(),
		text:    text,
	})
	return text
}

// refreshCloserEntry updates the closer cache for a changed event file. An
// appended file advances the cached tail parse; anything else (a shrink, a
// replaced inode, a window that moved past the cached offset, or an unreadable
// file) falls back to a fresh window read and is not cached when it fails.
func (t *FlaggedTick) refreshCloserEntry(
	path string,
	info os.FileInfo,
	prev closerCacheEntry,
	had bool,
) string {
	readAt := wallNow()
	var state *closerTailState
	var text string
	readable := false
	needReset := true
	if had && prev.state != nil && prev.info != nil && os.SameFile(prev.info, info) &&
		info.Size() > prev.size {
		state = prev.state.clone()
		text, readable, needReset = closerTailAdvance(path, info.Size(), state)
	}
	if needReset {
		state = newCloserTailState()
		text, readable = closerTailReset(path, info.Size(), state)
	}
	if !readable {
		return ""
	}
	t.storeCloserEntry(path, closerCacheEntry{
		size:    info.Size(),
		modTime: info.ModTime(),
		readAt:  readAt,
		text:    text,
		state:   state,
		info:    info,
	})
	return text
}

// storeCloserEntry writes one cache entry under the cache lock, dropping a full
// cache rather than growing it without limit.
func (t *FlaggedTick) storeCloserEntry(path string, entry closerCacheEntry) {
	t.closerMu.Lock()
	defer t.closerMu.Unlock()
	if t.closers == nil || len(t.closers) >= closerCacheLimit {
		// Bounded: a long-lived daemon sees every session's event file; a full
		// cache is dropped rather than grown without limit.
		t.closers = map[string]closerCacheEntry{}
	}
	t.closers[path] = entry
}

// transcriptDirState is one project directory's listing state: the directory
// mtime read BEFORE the listing, the instant the listing started, and the
// `<sid>.jsonl` base names it contributed to the index.
//
// The scannedAt guard is the same one the root carries: a directory whose mtime
// is not strictly older than the listing that read it may have changed in the
// same timestamp tick, which a coarse-grained filesystem cannot distinguish
// from no change, so the next call re-lists it.
type transcriptDirState struct {
	mtime     time.Time
	scannedAt time.Time
	files     []string
}

// cachedProjectTranscriptIndex returns the project transcript index, refreshing
// only the project directories whose mtime moved.
//
// Measured 2026-12-22 on the 300 s profile of v0.584.5: the per-tick index
// build (buildProjectTranscriptListing → os.ReadDir over every project
// directory) was 0.06 s of the 300 s window over three ticks, and a full
// rebuild ran whenever ANY directory moved — one new transcript re-listed every
// directory and rebuilt the whole 4,700-entry map. The index now keeps each
// directory's listing and re-lists only the directory whose mtime moved; a
// moved root (a project directory added or removed) still rebuilds everything.
// The index maps `<sid>.jsonl` to its paths only; a transcript's own mtime is
// still stat'ed by the caller that asks for it, so an appended transcript is
// seen on the tick that asks about it.
func (t *FlaggedTick) cachedProjectTranscriptIndex(dir string) projectTranscriptIndex {
	t.transcriptIndexMu.Lock()
	defer t.transcriptIndexMu.Unlock()
	if t.transcriptIndex == nil || t.transcriptIndexDir != dir {
		return t.rebuildTranscriptIndex(dir)
	}
	// A moved or unreadable root means a project directory was added or removed:
	// only the full listing can learn which, so rebuild.
	info, err := os.Stat(dir)
	if err != nil || !info.ModTime().Equal(t.transcriptIndexRoot) ||
		!info.ModTime().Before(t.transcriptIndexRootScannedAt) {
		return t.rebuildTranscriptIndex(dir)
	}
	for sub, state := range t.transcriptIndexDirs {
		subInfo, statErr := os.Stat(sub)
		if statErr != nil {
			// A vanished project directory is a root change, which was caught
			// above; any other stat error is answered by the full rebuild, which
			// records the failure rather than trusting the stale entries.
			return t.rebuildTranscriptIndex(dir)
		}
		if subInfo.ModTime().Equal(state.mtime) && state.mtime.Before(state.scannedAt) {
			continue
		}
		t.refreshTranscriptDir(sub)
	}
	return t.transcriptIndex
}

// rebuildTranscriptIndex lists the whole projects tree and caches the result.
// A failed or partial listing is NOT cached: caching it would poison every later
// tick until the directory mtime moves. The partial index answers this call
// only, as the per-tick build did, and the next call retries.
func (t *FlaggedTick) rebuildTranscriptIndex(dir string) projectTranscriptIndex {
	scannedAt := wallNow()
	index, dirs, root, ok := buildProjectTranscriptListing(dir, scannedAt)
	if !ok {
		return index
	}
	t.transcriptIndexDir = dir
	t.transcriptIndexRoot = root
	t.transcriptIndexRootScannedAt = scannedAt
	t.transcriptIndexDirs = dirs
	t.transcriptIndex = index
	return index
}

// refreshTranscriptDir re-lists one project directory whose mtime moved and
// replaces its entries in the cached index. A failed stat or listing leaves the
// directory's state untouched, so the next call retries it and the index keeps
// answering with the last good listing meanwhile.
func (t *FlaggedTick) refreshTranscriptDir(sub string) {
	scannedAt := wallNow()
	info, err := os.Stat(sub)
	if err != nil {
		return
	}
	state, err := listTranscriptDir(sub, info.ModTime(), scannedAt)
	if err != nil {
		return
	}
	removeTranscriptDirFromIndex(t.transcriptIndex, sub, t.transcriptIndexDirs[sub].files)
	addTranscriptDirToIndex(t.transcriptIndex, sub, state.files)
	t.transcriptIndexDirs[sub] = state
}

// buildProjectTranscriptListing lists every project directory once and returns
// the paths-by-base index plus the per-directory state it was built from. ok is
// false when the root or any project directory could not be listed: the partial
// index is still returned for the caller to use this once, but it must not be
// cached.
//
// Each directory's mtime is read BEFORE it is listed: a transcript added while
// the listing is in progress moves the directory's mtime past the recorded
// value, so the next scan sees the difference and re-lists it.
func buildProjectTranscriptListing(
	dir string,
	scannedAt time.Time,
) (projectTranscriptIndex, map[string]transcriptDirState, time.Time, bool) {
	index := projectTranscriptIndex{}
	dirs := map[string]transcriptDirState{}
	rootMtime := time.Time{}
	if info, err := os.Stat(dir); err == nil {
		rootMtime = info.ModTime()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return index, dirs, rootMtime, false
	}
	ok := true
	for _, entry := range entries {
		sub := filepath.Join(dir, entry.Name())
		info, statErr := os.Stat(sub)
		if statErr != nil || !info.IsDir() {
			continue
		}
		state, readErr := listTranscriptDir(sub, info.ModTime(), scannedAt)
		if readErr != nil {
			ok = false
			continue
		}
		dirs[sub] = state
		addTranscriptDirToIndex(index, sub, state.files)
	}
	return index, dirs, rootMtime, ok
}

// listTranscriptDir lists the `.jsonl` base names of one project directory.
func listTranscriptDir(sub string, modified, scannedAt time.Time) (transcriptDirState, error) {
	entries, err := os.ReadDir(sub)
	if err != nil {
		return transcriptDirState{}, err
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".jsonl") {
			files = append(files, name)
		}
	}
	return transcriptDirState{mtime: modified, scannedAt: scannedAt, files: files}, nil
}

// addTranscriptDirToIndex appends one directory's paths to the index.
func addTranscriptDirToIndex(index projectTranscriptIndex, sub string, files []string) {
	for _, name := range files {
		index[name] = append(index[name], filepath.Join(sub, name))
	}
}

// removeTranscriptDirFromIndex drops one directory's paths from the index,
// keeping the paths other directories contribute under the same base name.
func removeTranscriptDirFromIndex(index projectTranscriptIndex, sub string, files []string) {
	for _, name := range files {
		paths := index[name]
		kept := make([]string, 0, len(paths))
		for _, path := range paths {
			if filepath.Dir(path) != sub {
				kept = append(kept, path)
			}
		}
		if len(kept) == 0 {
			delete(index, name)
			continue
		}
		index[name] = kept
	}
}
