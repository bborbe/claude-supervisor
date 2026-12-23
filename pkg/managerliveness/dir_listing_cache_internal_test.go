// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// dirHas serves names from the mtime-keyed cache and re-reads when the
// directory's mtime moves, so a page added after a cached read is still found.
func TestDirHasCacheSeesAddedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "One.md"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	if name, ok := dirHas(dir, "one.md"); !ok || name != "One.md" {
		t.Fatalf("dirHas existing = (%q, %v), want (One.md, true)", name, ok)
	}
	if _, ok := dirHas(dir, "two.md"); ok {
		t.Fatal("dirHas found a file that does not exist")
	}

	// Add a page and move the directory's mtime; the next lookup must re-read.
	if err := os.WriteFile(filepath.Join(dir, "Two.md"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write two: %v", err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(dir, later, later); err != nil {
		t.Fatalf("chtimes two: %v", err)
	}
	if name, ok := dirHas(dir, "two.md"); !ok || name != "Two.md" {
		t.Fatalf("dirHas added = (%q, %v), want (Two.md, true)", name, ok)
	}
}

// A directory that cannot be read answers false rather than a cached result.
func TestDirHasMissingDirectory(t *testing.T) {
	if _, ok := dirHas(filepath.Join(t.TempDir(), "missing"), "x.md"); ok {
		t.Fatal("dirHas on a missing directory must be false")
	}
}
