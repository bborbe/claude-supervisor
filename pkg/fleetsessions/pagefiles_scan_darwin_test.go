// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package fleetsessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// buildPageDirFixture creates a page directory with a regular page, a non-page,
// a directory named like a page and a symlinked page pointing at a target
// outside the directory.
func buildPageDirFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	pages := filepath.Join(root, "25 Tasks")
	mustMkdir(t, filepath.Join(pages, "sub.md"))
	mustWrite(t, filepath.Join(pages, "a.md"), "one")
	mustWrite(t, filepath.Join(pages, "b.txt"), "two")
	target := filepath.Join(root, "target.md")
	mustWrite(t, target, "target")
	if err := os.Symlink(target, filepath.Join(pages, "link.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	return pages
}

func TestBulkListPageDirEntries(t *testing.T) {
	pages := buildPageDirFixture(t)
	entries, err := bulkListPageDir(context.Background(), pages)
	if err != nil {
		t.Fatalf("bulkListPageDir: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries, got %d: %+v", len(entries), entries)
	}
	byName := map[string]dirEntryInfo{}
	for _, entry := range entries {
		byName[entry.name] = entry
	}
	if byName["a.md"].size != 3 || !byName["a.md"].sizeKnown ||
		byName["a.md"].objType != vnodeTypeReg {
		t.Fatalf("unexpected a.md: %+v", byName["a.md"])
	}
	if byName["sub.md"].objType != vnodeTypeDir {
		t.Fatalf("unexpected sub.md: %+v", byName["sub.md"])
	}
	// The symlink is not a regular file in the bulk result, so listPageDir
	// follows it with os.Stat — to the target's size, like the per-entry path.
	if byName["link.md"].objType == vnodeTypeReg {
		t.Fatalf("expected symlink objType, got %+v", byName["link.md"])
	}
}

func TestListPageDirFollowsSymlink(t *testing.T) {
	pages := buildPageDirFixture(t)
	files := listPageDir(context.Background(), pages)
	if len(files) != 2 {
		t.Fatalf("expected 2 page files, got %d: %+v", len(files), files)
	}
	byFile := map[string]pageFile{}
	for _, file := range files {
		byFile[file.name] = file
	}
	if byFile["a.md"].size != 3 || byFile["link.md"].size != 6 {
		t.Fatalf("unexpected page files: %+v", byFile)
	}
}

func TestBulkListPageDirErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("missing directory", func(t *testing.T) {
		if _, err := bulkListPageDir(ctx, filepath.Join(t.TempDir(), "absent")); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := bulkListPageDir(cancelled, t.TempDir())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}
