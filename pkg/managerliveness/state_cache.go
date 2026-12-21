// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// wallNow is the current wall-clock time through libtime (the repository's
// clock type) for cache freshness stamps, which must be comparable with the
// filesystem's mtimes.
func wallNow() time.Time {
	return libtime.NewCurrentDateTime().Now().Time()
}

// stateFileCache is one state file's contents plus the listing facts they were
// read under.
type stateFileCache struct {
	size    int64
	modTime time.Time
	// readAt is when the contents were read. A cached entry is served only while
	// its listed modTime is strictly older than readAt: a write in the same
	// filesystem timestamp tick as the read cannot be told apart from no change,
	// so the file is re-read instead of trusting the cache.
	readAt time.Time
	data   []byte
}

// StateCache is the manager-liveness state directory's shared file cache.
//
// ⚠️ A Runner is built per invocation (pkg/manager_liveness_inproc.go), so the
// per-invocation memos cannot help across ticks. Measured 2026-12-21 on the
// 240 s profile of v0.571.3: ManagerLivenessJob.Run was 0.63 s over four ticks
// (os.ReadFile 0.32 s, os.Stat 0.20 s) reading each active subject's cadence,
// session, sleeping, arms, tail, reset and stopped files. The daemon passes one
// StateCache to every Runner it builds: each invocation bulk-lists the state
// directory once (pkg/bulkdir, getattrlistbulk), answers exists/mtime from that
// listing, and serves a file's contents from the cache while its size and
// modTime are unchanged. Only a file whose listing facts moved is read again.
//
// The listing itself is taken on every invocation: one getattrlistbulk call is
// cheaper than one stat per file, and a fresh listing keeps existence and mtime
// exact. Only the contents cache survives between invocations.
type StateCache struct {
	mu sync.Mutex
	// dir is the state directory the cached contents belong to; a different dir
	// drops them.
	dir   string
	files map[string]*stateFileCache
	// scanDir and readFile are injectable for tests; nil means bulkdir.ScanDir and
	// os.ReadFile.
	scanDir  func(ctx context.Context, dir string) ([]bulkdir.Entry, error)
	readFile func(path string) ([]byte, error)
}

// NewStateCache creates a shared liveness state cache.
func NewStateCache() *StateCache {
	return &StateCache{files: map[string]*stateFileCache{}}
}

// stateScan is one invocation's view over the state directory: the bulk listing
// taken at the start of the invocation plus the shared contents cache.
type stateScan struct {
	cache   *StateCache
	dir     string
	entries map[string]bulkdir.Entry
	// failed is set when the listing could not be trusted (the scan itself errored,
	// or the directory exists and cannot be read). Every lookup then falls back to
	// the direct os calls, so a broken bulk scan degrades to the previous
	// behaviour instead of reading every subject as UNARMED.
	failed bool
}

// scan takes one bulk listing of dir and returns this invocation's view.
func (c *StateCache) scan(ctx context.Context, dir string) *stateScan {
	if strings.TrimSpace(dir) == "" {
		// No state directory named: keep the direct relative-path reads the
		// previous code did rather than scanning the working directory.
		return &stateScan{cache: c, entries: map[string]bulkdir.Entry{}, failed: true}
	}
	scanDir := c.scanDir
	if scanDir == nil {
		scanDir = bulkdir.ScanDir
	}
	entries, err := scanDir(ctx, dir)
	scan := &stateScan{
		cache:   c,
		dir:     filepath.Clean(dir),
		entries: make(map[string]bulkdir.Entry, len(entries)),
	}
	if err != nil {
		scan.failed = true
		return scan
	}
	if len(entries) == 0 && dirUnreadable(dir) {
		scan.failed = true
		return scan
	}
	for _, entry := range entries {
		scan.entries[entry.Name] = entry
	}
	c.mu.Lock()
	if c.dir != scan.dir {
		c.dir = scan.dir
		c.files = map[string]*stateFileCache{}
	}
	if c.files == nil {
		c.files = map[string]*stateFileCache{}
	}
	for name := range c.files {
		if _, ok := scan.entries[name]; !ok {
			delete(c.files, name)
		}
	}
	c.mu.Unlock()
	return scan
}

// dirUnreadable distinguishes an existing-but-unreadable directory from an empty
// or missing one: pkg/bulkdir reports both as an empty listing.
func dirUnreadable(dir string) bool {
	_, err := os.ReadDir(dir)
	return err != nil && !os.IsNotExist(err)
}

// exists reports whether path exists, from the listing when it is in the state
// directory and by stat otherwise.
func (s *stateScan) exists(path string) bool {
	if s != nil && !s.failed && filepath.Clean(filepath.Dir(path)) == s.dir {
		_, ok := s.entries[filepath.Base(path)]
		return ok
	}
	return exists(path)
}

// mtime returns path's modification epoch, from the listing when it is in the
// state directory and by stat otherwise.
func (s *stateScan) mtime(path string) (float64, bool) {
	if s != nil && !s.failed && filepath.Clean(filepath.Dir(path)) == s.dir {
		entry, ok := s.entries[filepath.Base(path)]
		if !ok {
			return 0, false
		}
		if !entry.IsRegular {
			// A symlink's listing mtime is the link's; the direct stat follows it,
			// as the previous code did.
			return mtime(path)
		}
		return epochOf(entry.ModTime), true
	}
	return mtime(path)
}

// names returns every non-directory entry whose name ends with suffix, without
// the suffix.
func (s *stateScan) names(suffix string) []string {
	out := make([]string, 0, len(s.entries))
	for name, entry := range s.entries {
		if entry.IsDir || !strings.HasSuffix(name, suffix) {
			continue
		}
		out = append(out, strings.TrimSuffix(name, suffix))
	}
	return out
}

// read returns path's contents, served from the shared cache while its size and
// modTime are unchanged and older than the read that cached them.
//
// An absent entry answers the same *os.PathError a direct os.ReadFile returns,
// so os.IsNotExist and pyOSError render identically.
func (s *stateScan) read(path string) ([]byte, error) {
	if s == nil || s.failed || filepath.Clean(filepath.Dir(path)) != s.dir {
		return os.ReadFile(path)
	}
	entry, ok := s.entries[filepath.Base(path)]
	if !ok {
		return nil, &os.PathError{Op: "open", Path: path, Err: syscall.ENOENT}
	}
	if entry.IsDir {
		return nil, &os.PathError{Op: "read", Path: path, Err: syscall.EISDIR}
	}
	if !entry.IsRegular {
		// A symlink or special file: read directly, never cached under the link's
		// own listing facts.
		return os.ReadFile(path)
	}
	c := s.cache
	if c != nil {
		c.mu.Lock()
		cached := c.files[entry.Name]
		if cached != nil && cached.size == entry.Size &&
			cached.modTime.Equal(entry.ModTime) && cached.modTime.Before(cached.readAt) {
			data := cached.data
			c.mu.Unlock()
			return data, nil
		}
		c.mu.Unlock()
	}
	readFile := os.ReadFile
	if c != nil && c.readFile != nil {
		readFile = c.readFile
	}
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if c != nil {
		c.mu.Lock()
		if c.files == nil {
			c.files = map[string]*stateFileCache{}
		}
		c.files[entry.Name] = &stateFileCache{
			size:    entry.Size,
			modTime: entry.ModTime,
			readAt:  wallNow(),
			data:    data,
		}
		c.mu.Unlock()
	}
	return data, nil
}

// stateScan returns the invocation's state listing, taking it on first use.
func (r *Runner) stateScan() *stateScan {
	r.stateOnce.Do(func() {
		cache := r.StateCache
		if cache == nil {
			cache = &StateCache{}
		}
		if r.runCtx == nil {
			// No Run context (a direct helper call in a test): use the direct os
			// reads rather than inventing a context.
			r.stateView = &stateScan{cache: cache, entries: map[string]bulkdir.Entry{}, failed: true}
			return
		}
		r.stateView = cache.scan(r.runCtx, r.Config.StateDir)
	})
	return r.stateView
}

// stateResolve is resolve against the invocation's state listing: the prefixed
// record, else its pre-split twin, else the prefixed path.
func (r *Runner) stateResolve(s, ext string) (string, bool) {
	prefixed := r.path(s, ext)
	if r.stateScan().exists(prefixed) {
		return prefixed, false
	}
	if base := legacyBase(s); base != "" {
		legacy := r.path(base, ext)
		if r.stateScan().exists(legacy) {
			return legacy, true
		}
	}
	return prefixed, false
}
