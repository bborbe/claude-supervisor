// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package bulkdir lists one directory's direct children with their size and
// modification time. On darwin the metadata is read in bulk with
// getattrlistbulk (one syscall per buffer instead of one lstat per entry);
// elsewhere, or on any bulk failure, it falls back to os.ReadDir plus one
// Info per entry.
package bulkdir

import (
	"context"
	"os"
	"sort"
	"time"
)

// Entry is one direct child of a directory.
type Entry struct {
	Name      string
	IsDir     bool
	IsRegular bool
	Size      int64
	ModTime   time.Time
	// SizeKnown is false when the platform bulk scan returned no size for the
	// entry (e.g. a symlink); the darwin scan fills those few entries with a
	// single lstat so the result matches a per-entry stat.
	SizeKnown bool
}

// bulkScanDir is a variable so a spec can force the per-entry fallback.
var bulkScanDir = bulkScanDirPlatform

// ScanDir lists dir's direct children, sorted by name. On darwin the metadata
// is read in bulk with getattrlistbulk; elsewhere, or on any bulk failure, it
// falls back to os.ReadDir plus Info. A context that is already done is
// returned as its error, never as a silent fallback walk.
func ScanDir(ctx context.Context, dir string) ([]Entry, error) {
	entries, err := bulkScanDir(ctx, dir)
	if err == nil {
		return entries, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	entries = statDir(ctx, dir)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return entries, nil
}

// ScanDirChecked is ScanDir that reports a directory it could not list: the
// per-entry fallback swallows a failed os.ReadDir as an empty listing, so a
// caller that must not confuse "unreadable" with "empty" reads the error here.
// A directory that does not exist returns its not-exist error.
func ScanDirChecked(ctx context.Context, dir string) ([]Entry, error) {
	entries, err := bulkScanDir(ctx, dir)
	if err == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return entries, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	dirEntries, readErr := os.ReadDir(dir)
	if readErr != nil {
		return nil, readErr
	}
	entries = entriesFromDirEntries(ctx, dirEntries)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return entries, nil
}

// statDir is the per-entry fallback: os.ReadDir plus one Info per entry. It
// tolerates entries that vanish between the listing and the stat.
func statDir(ctx context.Context, dir string) []Entry {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	return entriesFromDirEntries(ctx, dirEntries)
}

// entriesFromDirEntries builds the entry list from one os.ReadDir result. An
// entry whose Info fails is skipped: it vanished between the listing and the
// stat, which is not a directory read failure.
func entriesFromDirEntries(ctx context.Context, dirEntries []os.DirEntry) []Entry {
	entries := make([]Entry, 0, len(dirEntries))
	for _, entry := range dirEntries {
		if err := ctx.Err(); err != nil {
			return entries
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		entries = append(entries, Entry{
			Name:      entry.Name(),
			IsDir:     entry.IsDir(),
			IsRegular: entry.Type().IsRegular(),
			Size:      info.Size(),
			ModTime:   info.ModTime(),
			SizeKnown: true,
		})
	}
	return entries
}

// sortEntries orders entries by name so the result is deterministic and a
// digest built from it is stable across calls.
func sortEntries(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
}
