// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// DefaultPaneCachePath resolves the pane-join cache file:
// SUPERVISOR_READINGS_PANE_CACHE, else
// $XDG_STATE_HOME/claude-supervisor/round-readings-pane-cache.tsv (XDG default
// ~/.local/state). "" disables the cache (home unresolvable or env "off").
func DefaultPaneCachePath() string {
	if fromEnv := os.Getenv("SUPERVISOR_READINGS_PANE_CACHE"); fromEnv != "" {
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
	return filepath.Join(base, "claude-supervisor", "round-readings-pane-cache.tsv")
}

// paneRecord is one pane's newest event-log record within one log file: the
// three fields SessionForPane reads (`pane`, `ts`, `session_id`), nothing else.
type paneRecord struct {
	Pane    string  `json:"p"`
	TS      float64 `json:"ts"`
	Session string  `json:"s"`
}

// paneFileCache is one events log's per-pane fold, keyed by the file's
// (size, mtime) fingerprint.
type paneFileCache struct {
	Size    int64
	ModTime int64
	Records []paneRecord
}

// paneCacheHeader versions the cache file format. A file carrying any other
// header is ignored and rebuilt from the logs.
const paneCacheHeader = "round-readings-pane-cache v1"

// resolvePaneSessions answers the digit panes' session ids through the events
// logs, reusing the per-file fold of every log whose (size, mtime) is unchanged.
//
// The fold is LogItems + SessionForPane's answer, computed incrementally: the
// attention dir holds 4,343 `*.events.jsonl` files, 169 MB, of which a handful
// change per minute — reading and unmarshalling all of them on every invocation
// cost ~2.1 s CPU and ~320 MB RSS (measured 2026-12-21), while the per-file fold
// is 3,769 records in total. Only a changed or new log is re-read; a log that
// vanished is dropped.
func resolvePaneSessions(
	ctx context.Context,
	attentionDir string,
	cachePath string,
	panes []string,
) map[string]bool {
	out := map[string]bool{}
	if len(panes) == 0 {
		return out
	}
	entries, err := bulkdir.ScanDir(ctx, attentionDir)
	if err != nil {
		return out
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	cached := loadPaneCache(cachePath)
	next := make(map[string]paneFileCache, len(cached))
	changed := false
	best := map[string]paneRecord{}
	for _, entry := range entries {
		if entry.IsDir || !strings.HasSuffix(entry.Name, ".events.jsonl") {
			continue
		}
		path := filepath.Join(attentionDir, entry.Name)
		size, modTime := entry.Size, entry.ModTime
		if !entry.IsRegular || !entry.SizeKnown {
			info, statErr := os.Stat(path)
			if statErr != nil || info.IsDir() {
				continue
			}
			size, modTime = info.Size(), info.ModTime()
		}
		file, ok := cached[path]
		if !ok || file.Size != size || file.ModTime != modTime.UnixNano() {
			file = paneFileCache{
				Size:    size,
				ModTime: modTime.UnixNano(),
				Records: foldPaneRecords(path),
			}
			changed = true
		}
		next[path] = file
		for _, record := range file.Records {
			current, seen := best[record.Pane]
			if !seen || record.TS >= current.TS {
				best[record.Pane] = record
			}
		}
	}
	if len(next) != len(cached) {
		changed = true
	}
	if changed {
		savePaneCache(cachePath, next)
	}
	for _, pane := range panes {
		if record, ok := best[pane]; ok && record.Session != "" {
			out[record.Session] = true
		}
	}
	return out
}

// foldPaneRecords folds one events log and keeps each pane's newest record.
//
// The selection mirrors SessionForPane: the newest ts wins, and a tie keeps the
// later record in fold order. A file that cannot be read folds to no records —
// the same answer LogItems gives it.
func foldPaneRecords(path string) []paneRecord {
	items := foldLogFile(path)
	index := map[string]int{}
	out := make([]paneRecord, 0, 4)
	for _, item := range items {
		pane := fmt.Sprint(item["pane"])
		ts, _ := asNumber(item["ts"])
		sessionID, _ := item["session_id"].(string)
		if at, ok := index[pane]; ok {
			if ts >= out[at].TS {
				out[at].TS = ts
				out[at].Session = sessionID
			}
			continue
		}
		index[pane] = len(out)
		out = append(out, paneRecord{Pane: pane, TS: ts, Session: sessionID})
	}
	return out
}

// loadPaneCache reads the pane-join cache. Any missing, unreadable or malformed
// file yields an empty cache, so a corrupt cache costs a rebuild and never a
// wrong answer.
//
// The format is one line per events log, tab-separated:
//
//	<size>\t<modtime unixnano>\t<json records>\t<path>
//
// The path is the last field so a path carrying a tab survives intact.
func loadPaneCache(path string) map[string]paneFileCache {
	out := map[string]paneFileCache{}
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
	if !scanner.Scan() || scanner.Text() != paneCacheHeader {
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
		var records []paneRecord
		if err := json.Unmarshal([]byte(parts[2]), &records); err != nil {
			continue
		}
		out[parts[3]] = paneFileCache{Size: size, ModTime: modTime, Records: records}
	}
	return out
}

// savePaneCache writes the pane-join cache atomically (temp file then rename) so a
// concurrent reader sees either the old or the new file, never a partial one. A
// write failure is not fatal: the cache is an optimisation, and the next run
// simply rebuilds.
func savePaneCache(path string, files map[string]paneFileCache) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	paths := make([]string, 0, len(files))
	for logPath := range files {
		paths = append(paths, logPath)
	}
	sort.Strings(paths)
	var body strings.Builder
	body.WriteString(paneCacheHeader)
	body.WriteByte('\n')
	for _, logPath := range paths {
		file := files[logPath]
		encoded, err := json.Marshal(file.Records)
		if err != nil {
			continue
		}
		body.WriteString(strconv.FormatInt(file.Size, 10))
		body.WriteByte('\t')
		body.WriteString(strconv.FormatInt(file.ModTime, 10))
		body.WriteByte('\t')
		body.Write(encoded)
		body.WriteByte('\t')
		body.WriteString(logPath)
		body.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".round-readings-pane-cache-*.tmp")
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
