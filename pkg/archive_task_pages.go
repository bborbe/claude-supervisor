// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// TaskPageEntry is one task page under a tasks directory: its slash-separated
// path relative to the tasks directory — "Alpha.md" for a page in the live
// folder, "archive/2026/12/01/Alpha.md" for an archived one — and its base
// file name.
type TaskPageEntry struct {
	RelPath string
	Base    string
}

// TaskPageEntries lists the markdown task pages under tasksDir: the live
// top-folder pages first, in os.ReadDir order, then every page under
// tasksDir/archive/ in lexical path order. A missing or unreadable tasksDir
// returns nil, and a vault with no archive folder simply contributes no archive
// entries. Only regular files ending in ".md" are returned.
//
// Callers that resolve a name to a page use the order as priority: a live page
// wins over an archived page of the same name.
func TaskPageEntries(tasksDir string) []TaskPageEntry {
	entries, err := resolveReadDir(tasksDir)
	if err != nil {
		return nil
	}
	out := make([]TaskPageEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		if !isRegularFile(filepath.Join(tasksDir, entry.Name())) {
			continue
		}
		out = append(out, TaskPageEntry{RelPath: entry.Name(), Base: entry.Name()})
	}
	return append(out, archivePageEntries(tasksDir)...)
}

// archivePageEntries lists the markdown task pages under tasksDir/archive/ in
// lexical path order — the archive half of TaskPageEntries, without the live
// top-folder listing.
func archivePageEntries(tasksDir string) []TaskPageEntry {
	archiveDir := filepath.Join(tasksDir, "archive")
	var archived []TaskPageEntry
	// WalkDir's error is ignored on purpose: an unreadable archive subtree must
	// not hide the live pages already collected.
	_ = resolveWalkDir(archiveDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		if !isRegularFile(path) {
			return nil
		}
		rel, relErr := filepath.Rel(tasksDir, path)
		if relErr != nil {
			return nil
		}
		archived = append(archived, TaskPageEntry{
			RelPath: filepath.ToSlash(rel),
			Base:    d.Name(),
		})
		return nil
	})
	sort.Slice(archived, func(i, j int) bool {
		return archived[i].RelPath < archived[j].RelPath
	})
	return archived
}

// isRegularFile reports whether path is a regular file, following symlinks the
// way Python's os.path.isfile does.
func isRegularFile(path string) bool {
	info, err := resolveStat(path)
	return err == nil && info.Mode().IsRegular()
}
