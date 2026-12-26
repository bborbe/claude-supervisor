// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// taskIndexCacheEntry is one page's cached parse result, keyed by the page's
// (path, size, mtime) fingerprint. A page whose size and mtime are unchanged is
// not opened again — the same blind spot the in-memory TaskIndexCache accepts:
// a page rewritten to the same size inside the filesystem's mtime resolution
// keeps its old verdict.
//
// The parsed state is stored beside the stamp so a cold rebuild seeded from
// this file answers the same TaskMeta the walk would have answered, without
// opening the page.
type taskIndexCacheEntry struct {
	Size      int64
	ModTime   int64
	SessionID string
	Stamped   bool
	Status    string
	Phase     string
	OpenBoxes int
	DeferDate string
}

// taskIndexCacheHeader versions the cache file format. A file carrying any
// other header is ignored and rebuilt from the pages.
const taskIndexCacheHeader = "fleet-task-index-cache v1"

// DefaultTaskIndexCachePath resolves the TaskIndexCache fingerprint cache file:
// CLAUDE_WRAPPER_TASK_INDEX_CACHE, else
// $XDG_STATE_HOME/claude-supervisor/task-index-cache.tsv (XDG's default user
// state dir when unset). "" disables the cache (home unresolvable or env "off").
func DefaultTaskIndexCachePath() string {
	if fromEnv := os.Getenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE"); fromEnv != "" {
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
	return filepath.Join(base, "claude-supervisor", "task-index-cache.tsv")
}

// loadTaskIndexCache reads the fingerprint cache. Any missing, unreadable or
// malformed file yields an empty cache, so a corrupt cache costs a rebuild and
// never a wrong answer.
//
// The format is one line per page, tab-separated:
//
//	<size>\t<modtime unixnano>\t<stamped 0|1>\t<open boxes>\t<session id>\t<status>\t<phase>\t<defer date>\t<path>
//
// The path is the last field so a path carrying a tab survives intact.
func loadTaskIndexCache(path string) map[string]taskIndexCacheEntry {
	out := map[string]taskIndexCacheEntry{}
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
	if !scanner.Scan() || scanner.Text() != taskIndexCacheHeader {
		return out
	}
	for scanner.Scan() {
		parts := strings.SplitN(scanner.Text(), "\t", 9)
		if len(parts) != 9 {
			continue
		}
		size, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			continue
		}
		modTime, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		openBoxes, err := strconv.Atoi(parts[3])
		if err != nil {
			continue
		}
		entryPath := parts[8]
		if entryPath == "" {
			continue
		}
		out[entryPath] = taskIndexCacheEntry{
			Size:      size,
			ModTime:   modTime,
			Stamped:   parts[2] == "1",
			OpenBoxes: openBoxes,
			SessionID: parts[4],
			Status:    parts[5],
			Phase:     parts[6],
			DeferDate: parts[7],
		}
	}
	return out
}

// saveTaskIndexCache writes the fingerprint cache atomically (temp file then
// rename) so a crash mid-write cannot leave a truncated cache that the next
// load would trust.
func saveTaskIndexCache(path string, entries map[string]taskIndexCacheEntry) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return
	}
	var body strings.Builder
	body.WriteString(taskIndexCacheHeader)
	body.WriteString("\n")
	sanitize := func(value string) string {
		return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(value)
	}
	paths := make([]string, 0, len(entries))
	for entryPath := range entries {
		paths = append(paths, entryPath)
	}
	slices.Sort(paths)
	for _, entryPath := range paths {
		entry := entries[entryPath]
		stamped := "0"
		if entry.Stamped {
			stamped = "1"
		}
		body.WriteString(strconv.FormatInt(entry.Size, 10))
		body.WriteString("\t")
		body.WriteString(strconv.FormatInt(entry.ModTime, 10))
		body.WriteString("\t")
		body.WriteString(stamped)
		body.WriteString("\t")
		body.WriteString(strconv.Itoa(entry.OpenBoxes))
		body.WriteString("\t")
		body.WriteString(sanitize(entry.SessionID))
		body.WriteString("\t")
		body.WriteString(sanitize(entry.Status))
		body.WriteString("\t")
		body.WriteString(sanitize(entry.Phase))
		body.WriteString("\t")
		body.WriteString(sanitize(entry.DeferDate))
		body.WriteString("\t")
		body.WriteString(entryPath)
		body.WriteString("\n")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fleet-task-index-cache-*.tmp")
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
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
	}
}
