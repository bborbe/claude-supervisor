// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// dtachTranscriptCache caches the projects-directory listing across Dtach text
// reads.
//
// dtachTranscriptPath used `filepath.Glob(~/.claude/projects/*/<sid>.jsonl)`
// per request, which listed every project directory (55 dirs, thousands of
// entries) for one transcript: measured 4.17 s of the 6.40 s handler.Dtach in
// the v0.600.1 300 s profile
// (/tmp/claude-wrapper-v0.600.1-profile-20261225-2234.pb.gz, 27.52 s total).
// The listing is rebuilt only when the projects root or a project directory
// mtime moves, reusing the flagged tick's mtime-refreshed index
// (buildProjectTranscriptListing / listTranscriptDir).
type dtachTranscriptCache struct {
	mu            sync.Mutex
	dir           string
	index         projectTranscriptIndex
	dirs          map[string]transcriptDirState
	root          time.Time
	rootScannedAt time.Time
}

// dtachTranscripts is the process-wide transcript index for Dtach reads.
var dtachTranscripts = &dtachTranscriptCache{}

// path answers the transcript path for a session id, or "" when none exists.
// The first existing copy wins, as the sorted Glob match did.
func (c *dtachTranscriptCache) path(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return c.pathIn(filepath.Join(home, ".claude", "projects"), sessionID)
}

// pathIn is path against an explicit projects directory, for tests.
func (c *dtachTranscriptCache) pathIn(projectsDir, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	paths := c.current(projectsDir)[sessionID+".jsonl"]
	for _, path := range paths {
		if _, statErr := os.Stat(path); statErr == nil {
			return path
		}
	}
	return ""
}

// current returns the index for dir, rebuilding or refreshing only what moved.
func (c *dtachTranscriptCache) current(dir string) projectTranscriptIndex {
	if c.index == nil || c.dir != dir {
		return c.rebuild(dir)
	}
	// A moved or unreadable root means a project directory was added or removed:
	// only the full listing can learn which, so rebuild.
	info, err := os.Stat(dir)
	if err != nil || !info.ModTime().Equal(c.root) ||
		!info.ModTime().Before(c.rootScannedAt) {
		return c.rebuild(dir)
	}
	for sub, state := range c.dirs {
		subInfo, statErr := os.Stat(sub)
		if statErr != nil {
			return c.rebuild(dir)
		}
		if subInfo.ModTime().Equal(state.mtime) && state.mtime.Before(state.scannedAt) {
			continue
		}
		c.refresh(sub)
	}
	return c.index
}

// rebuild lists the whole projects tree and caches the result. A failed or
// partial listing is NOT cached: the partial index answers this call only and
// the next call retries.
func (c *dtachTranscriptCache) rebuild(dir string) projectTranscriptIndex {
	scannedAt := wallNow()
	index, dirs, root, ok := buildProjectTranscriptListing(dir, scannedAt)
	if !ok {
		return index
	}
	c.dir = dir
	c.index = index
	c.dirs = dirs
	c.root = root
	c.rootScannedAt = scannedAt
	return index
}

// refresh re-lists one project directory whose mtime moved and replaces its
// entries in the cached index. A failed stat or listing leaves the directory's
// state untouched, so the next call retries it.
func (c *dtachTranscriptCache) refresh(sub string) {
	scannedAt := wallNow()
	info, err := os.Stat(sub)
	if err != nil {
		return
	}
	state, err := listTranscriptDir(sub, info.ModTime(), scannedAt)
	if err != nil {
		return
	}
	removeTranscriptDirFromIndex(c.index, sub, c.dirs[sub].files)
	addTranscriptDirToIndex(c.index, sub, state.files)
	c.dirs[sub] = state
}

// TranscriptExists reports whether a recorded session id has a transcript under
// the Claude projects root. The open decision uses it to treat a recorded id
// whose conversation is gone as never-opened and create fresh instead of
// resuming it (`claude --resume` exits at once with "No conversation found").
//
// A lookup that cannot be performed (no home dir, an unreadable projects root)
// reports TRUE: keeping the resume is the safe default, because creating fresh
// beside a live conversation would start a duplicate and overwrite the
// recorded id.
func TranscriptExists(sessionID string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	return transcriptExistsIn(filepath.Join(home, ".claude", "projects"), sessionID)
}

// transcriptExistsIn is TranscriptExists against an explicit projects root.
func transcriptExistsIn(projectsDir, sessionID string) bool {
	// ReadDir, not Stat: an existing-but-unreadable root must fail open too.
	if _, err := os.ReadDir(projectsDir); err != nil {
		return true
	}
	return dtachTranscripts.pathIn(projectsDir, sessionID) != ""
}
