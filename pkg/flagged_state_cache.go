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

// cachedProjectTranscriptIndex returns the project transcript index, rebuilt
// only when the projects root or any project directory's mtime moved.
//
// Measured 2026-12-21 on the 240 s profile of v0.571.3: the per-tick index
// build (buildProjectTranscriptIndex → os.ReadDir over every project directory)
// was 0.07 s of the 1.14 s FlaggedTick.Run over three ticks. The index maps
// `<sid>.jsonl` to its paths only; a transcript's own mtime is still stat'ed by
// the caller that asks for it, so an appended transcript is seen on the tick
// that asks about it.
func (t *FlaggedTick) cachedProjectTranscriptIndex(dir string) projectTranscriptIndex {
	t.transcriptIndexMu.Lock()
	defer t.transcriptIndexMu.Unlock()
	if t.transcriptIndexStale(dir) {
		scannedAt := wallNow()
		index, dirs, root, ok := buildProjectTranscriptListing(dir)
		if !ok {
			// A failed or partial listing is NOT cached: caching it would poison
			// every later tick until the directory mtime moves. The partial index
			// answers this call only, as the per-tick build did, and the next call
			// retries.
			return index
		}
		t.transcriptIndexScannedAt = scannedAt
		t.transcriptIndex, t.transcriptIndexDirs, t.transcriptIndexRoot = index, dirs, root
		t.transcriptIndexDir = dir
	}
	return t.transcriptIndex
}

// transcriptIndexStale reports whether the cached index no longer matches the
// disk: a different root, an unreadable root, any project directory whose mtime
// moved (a transcript added or removed), or a recorded mtime that is not
// strictly older than the scan — a change in the same timestamp tick as the
// listing, which a coarse-grained filesystem cannot distinguish from no change.
func (t *FlaggedTick) transcriptIndexStale(dir string) bool {
	if t.transcriptIndex == nil || t.transcriptIndexDir != dir {
		return true
	}
	info, err := os.Stat(dir)
	if err != nil || !info.ModTime().Equal(t.transcriptIndexRoot) ||
		!info.ModTime().Before(t.transcriptIndexScannedAt) {
		return true
	}
	for sub, modified := range t.transcriptIndexDirs {
		subInfo, statErr := os.Stat(sub)
		if statErr != nil || !subInfo.ModTime().Equal(modified) ||
			!modified.Before(t.transcriptIndexScannedAt) {
			return true
		}
	}
	return false
}

// buildProjectTranscriptListing lists every project directory once and returns
// the paths-by-base index plus the mtimes it was built from. ok is false when
// the root or any project directory could not be listed: the partial index is
// still returned for the caller to use this once, but it must not be cached.
//
// Each directory's mtime is read BEFORE it is listed: a transcript added while
// the listing is in progress moves the directory's mtime past the recorded
// value, so the next scan sees the difference and rebuilds.
func buildProjectTranscriptListing(
	dir string,
) (projectTranscriptIndex, map[string]time.Time, time.Time, bool) {
	index := projectTranscriptIndex{}
	dirMtimes := map[string]time.Time{}
	rootMtime := time.Time{}
	if info, err := os.Stat(dir); err == nil {
		rootMtime = info.ModTime()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return index, dirMtimes, rootMtime, false
	}
	ok := true
	for _, entry := range entries {
		sub := filepath.Join(dir, entry.Name())
		info, statErr := os.Stat(sub)
		if statErr != nil || !info.IsDir() {
			continue
		}
		dirMtimes[sub] = info.ModTime()
		files, readErr := os.ReadDir(sub)
		if readErr != nil {
			ok = false
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			index[name] = append(index[name], filepath.Join(sub, name))
		}
	}
	return index, dirMtimes, rootMtime, ok
}
