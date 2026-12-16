// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// This file is slice 4 of the `scripts/flagged-rows.py` → Go port: the page
// cache's stable pieces — `cacheable()`, `load_cache()`, `save_cache()` and the
// on-disk entry shape. The run-scoped `cached_skip()` (the old/new/hits state) is
// deferred to the wiring slice, because its Go shape depends on the collector's
// run context.

// FlaggedCacheVersion is `flagged-rows.py`'s CACHE_VERSION. Bump it when the
// cached verdict's meaning changes, so an old file is discarded whole.
const FlaggedCacheVersion = 1

// FlaggedCacheEntry is one cached skip verdict, keyed by page path in the file.
// The JSON tags are the Python's: `k` kind, `m` mtime-ns, `s` size, `r` reason.
type FlaggedCacheEntry struct {
	Kind    string `json:"k"`
	MTimeNS int64  `json:"m"`
	Size    int64  `json:"s"`
	Reason  string `json:"r"`
}

// FlaggedCacheFile is the cache's on-disk shape.
type FlaggedCacheFile struct {
	Version int                          `json:"version"`
	Entries map[string]FlaggedCacheEntry `json:"entries"`
}

// FlaggedCachePath is the default cache file, outside every repo and vault on
// purpose (a vault autocommits).
func FlaggedCachePath() string {
	root := defaultStateRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "flagged-rows-cache.json")
}

// FlaggedCacheable reports whether a skip reason is a pure function of the page's
// own bytes — the port of `cacheable()`. Only `not flagged` and `status is …` are:
// `deferred` depends on the clock, `unreadable page` can be transient, and an
// eligible row depends on liveness, so all three re-read every run.
func FlaggedCacheable(reason string) bool {
	return reason == "not flagged" || strings.HasPrefix(reason, "status is ")
}

// LoadFlaggedCache returns the cache's entries, or an empty map when the file is
// absent, unreadable or of another version — the port of `load_cache()`.
func LoadFlaggedCache(path string) map[string]FlaggedCacheEntry {
	empty := map[string]FlaggedCacheEntry{}
	if path == "" {
		return empty
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var file FlaggedCacheFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return empty
	}
	if file.Version != FlaggedCacheVersion || file.Entries == nil {
		return empty
	}
	return file.Entries
}

// SaveFlaggedCache writes the cache atomically — the port of `save_cache()`. A
// failed write never fails the run: the Python reports it to stderr and drops the
// temp file; this drops the temp file and leaves the reporting to the caller.
func SaveFlaggedCache(path string, entries map[string]FlaggedCacheEntry) {
	if path == "" {
		return
	}
	temp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	body, err := json.Marshal(FlaggedCacheFile{Version: FlaggedCacheVersion, Entries: entries})
	if err != nil {
		return
	}
	if err := os.WriteFile(temp, body, 0o644); err != nil {
		_ = os.Remove(temp)
		return
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
	}
}
