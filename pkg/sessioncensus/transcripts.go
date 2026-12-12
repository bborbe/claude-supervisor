// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// transcriptHit is one resolved transcript: the newest `<projects>/*/<id>.jsonl`
// for a session id, with the size and modification time the cache is keyed on.
type transcriptHit struct {
	path    string
	size    int64
	modTime time.Time
}

// transcriptIndex resolves a session id to its newest transcript from a
// per-directory mtime-cached listing.
//
// ⚠️ This is what makes the census cheap, and it replaces the naive form
// directly: `filepath.Glob(<projects>/*/<id>.jsonl)` per session id re-reads and
// sorts EVERY project directory once per id, and one of those directories holds
// ~7 600 entries (measured 2026-12-11, 4-8 s to read under load). Here the
// directory list is read once per tick and only the directories whose mtime
// moved are read again, so the cost is paid once rather than once per session.
type transcriptIndex struct {
	lister pkg.TranscriptLister

	mu    sync.Mutex
	byDir map[string]indexedDir
}

// indexedDir is one project directory's last listing.
type indexedDir struct {
	modTime time.Time
	files   map[string]string // file name -> path
}

// newTranscriptIndex builds an index over lister, defaulting to the filesystem.
func newTranscriptIndex(lister pkg.TranscriptLister) *transcriptIndex {
	if lister == nil {
		lister = pkg.NewTranscriptLister()
	}
	return &transcriptIndex{lister: lister, byDir: map[string]indexedDir{}}
}

// refresh re-reads the project directory list and the directories whose mtime
// moved since they were last read.
//
// A failed read keeps that directory's previous listing rather than dropping
// it: one bad read must not make a live session's transcript look absent, and
// absent is what the census reports as a zero.
func (i *transcriptIndex) refresh(ctx context.Context, projectsDir string) {
	if projectsDir == "" {
		return
	}
	dirs, err := i.lister.Dirs(ctx, projectsDir)
	if err != nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		// A cancelled tick stops here rather than reading up to 90 directories
		// it will not be able to report on. The index keeps each unread
		// directory's previous listing, so the next tick is not left blind.
		if ctx.Err() != nil {
			return
		}
		seen[dir.Path] = struct{}{}
		if cached, ok := i.byDir[dir.Path]; ok && cached.modTime.Equal(dir.ModTime) {
			continue
		}
		files, readErr := i.lister.Files(ctx, dir.Path)
		if readErr != nil {
			continue
		}
		byName := make(map[string]string, len(files))
		for _, file := range files {
			byName[file.Name] = file.Path
		}
		i.byDir[dir.Path] = indexedDir{modTime: dir.ModTime, files: byName}
	}
	for path := range i.byDir {
		if _, ok := seen[path]; !ok {
			delete(i.byDir, path)
		}
	}
}

// newest returns the newest transcript for a session id.
//
// ⚠️ The session id is matched as an EXACT file name (`<id>.jsonl`), which is
// what the glob it replaces matched. The liveness oracle matches ids as
// prefixes instead; that is its contract, not this one's, and widening the
// match here would attribute one session's tokens to another.
//
// Several directories may hold the same id (one session resumed from two cwds);
// the NEWEST mtime wins, as it did under the glob.
func (i *transcriptIndex) newest(sessionID string) (transcriptHit, bool) {
	if sessionID == "" {
		return transcriptHit{}, false
	}
	name := sessionID + ".jsonl"
	i.mu.Lock()
	paths := make([]string, 0, 2)
	for _, dir := range i.byDir {
		if path, ok := dir.files[name]; ok {
			paths = append(paths, path)
		}
	}
	i.mu.Unlock()

	var newest transcriptHit
	found := false
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !found || info.ModTime().After(newest.modTime) {
			newest = transcriptHit{path: path, size: info.Size(), modTime: info.ModTime()}
			found = true
		}
	}
	return newest, found
}
