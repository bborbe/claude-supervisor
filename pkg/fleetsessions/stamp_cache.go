// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// stampCacheEntry is one page's cached stamp verdict, keyed by the page's
// (size, mtime) fingerprint. A page whose size and mtime are unchanged is not
// opened again — the same blind spot the TaskIndexCache accepts: a page rewritten
// to the same size inside the filesystem's mtime resolution keeps its old verdict.
type stampCacheEntry struct {
	Size      int64
	ModTime   int64
	SessionID string
	Stamped   bool
}

// stampCacheHeader versions the cache file format. A file carrying any other
// header is ignored and rebuilt from the pages.
const stampCacheHeader = "fleet-stamps-cache v1"

// DefaultStampsCachePath resolves the TaskStamps fingerprint cache file:
// CLAUDE_WRAPPER_STAMPS_CACHE, else
// $XDG_STATE_HOME/claude-supervisor/fleet-stamps-cache.tsv (XDG default
// ~/.local/state). "" disables the cache (home unresolvable or env "off").
func DefaultStampsCachePath() string {
	if fromEnv := os.Getenv("CLAUDE_WRAPPER_STAMPS_CACHE"); fromEnv != "" {
		if fromEnv == "off" {
			return ""
		}
		return fromEnv
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "claude-supervisor", "fleet-stamps-cache.tsv")
}

// loadStampCache reads the fingerprint cache. Any missing, unreadable or
// malformed file yields an empty cache, so a corrupt cache costs a rebuild and
// never a wrong answer.
//
// The format is one line per page, tab-separated:
//
//	<size>\t<modtime unixnano>\t<session id or empty>\t<path>
//
// The path is the last field so a path carrying a tab survives intact.
func loadStampCache(path string) map[string]stampCacheEntry {
	out := map[string]stampCacheEntry{}
	if path == "" {
		return out
	}
	file, err := os.Open(path)
	if err != nil {
		return out
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !scanner.Scan() || scanner.Text() != stampCacheHeader {
		return out
	}
	for scanner.Scan() {
		parts := strings.SplitN(scanner.Text(), "\t", 4)
		if len(parts) != 4 {
			continue
		}
		size, sizeErr := strconv.ParseInt(parts[0], 10, 64)
		modTime, timeErr := strconv.ParseInt(parts[1], 10, 64)
		if sizeErr != nil || timeErr != nil {
			continue
		}
		out[parts[3]] = stampCacheEntry{
			Size:      size,
			ModTime:   modTime,
			SessionID: parts[2],
			Stamped:   parts[2] != "",
		}
	}
	return out
}

// saveStampCache writes the fingerprint cache atomically (temp file then rename)
// so a concurrent reader sees either the old or the new file, never a partial one.
// A write failure is not fatal: the cache is an optimisation, and the next run
// simply rebuilds.
func saveStampCache(path string, entries map[string]stampCacheEntry) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	paths := make([]string, 0, len(entries))
	for pagePath := range entries {
		paths = append(paths, pagePath)
	}
	sort.Strings(paths)
	var body strings.Builder
	body.WriteString(stampCacheHeader)
	body.WriteByte('\n')
	for _, pagePath := range paths {
		entry := entries[pagePath]
		body.WriteString(strconv.FormatInt(entry.Size, 10))
		body.WriteByte('\t')
		body.WriteString(strconv.FormatInt(entry.ModTime, 10))
		body.WriteByte('\t')
		if entry.Stamped {
			body.WriteString(entry.SessionID)
		}
		body.WriteByte('\t')
		body.WriteString(pagePath)
		body.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fleet-stamps-cache-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(body.String()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Chmod(tmpPath, 0o600)
	_ = os.Rename(tmpPath, path)
}
