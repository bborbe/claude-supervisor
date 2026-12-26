// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTaskIndexCacheFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "task-index-cache.tsv")
	entries := map[string]taskIndexCacheEntry{
		"/v/25 Tasks/One.md": {
			Size: 10, ModTime: 1234567890, SessionID: "sess-1", Stamped: true,
			Status: "in_progress", Phase: "execution", OpenBoxes: 2, DeferDate: "2026-12-26",
		},
		"/v/25 Tasks/Two.md": {
			Size: 20, ModTime: 9876543210, Stamped: false,
		},
	}
	saveTaskIndexCache(path, entries)
	got := loadTaskIndexCache(path)
	if len(got) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(got))
	}
	if got["/v/25 Tasks/One.md"] != entries["/v/25 Tasks/One.md"] {
		t.Fatalf("round trip mismatch: %+v vs %+v", got["/v/25 Tasks/One.md"], entries["/v/25 Tasks/One.md"])
	}
	if got["/v/25 Tasks/Two.md"] != entries["/v/25 Tasks/Two.md"] {
		t.Fatalf("round trip mismatch: %+v vs %+v", got["/v/25 Tasks/Two.md"], entries["/v/25 Tasks/Two.md"])
	}
}

func TestTaskIndexCacheFileSanitizesTabInState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "task-index-cache.tsv")
	saveTaskIndexCache(path, map[string]taskIndexCacheEntry{
		"/v/25 Tasks/One.md": {Size: 1, ModTime: 2, Stamped: true, Status: "in\tprogress"},
	})
	got := loadTaskIndexCache(path)
	if got["/v/25 Tasks/One.md"].Status != "in progress" {
		t.Fatalf("expected sanitized status, got %q", got["/v/25 Tasks/One.md"].Status)
	}
}

func TestTaskIndexCacheFileIgnoresCorruptOrForeignFile(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.tsv")
	if err := os.WriteFile(bad, []byte("fleet-stamps-cache v1\n1\t2\t1\t0\tsess\tstatus\tphase\t\t/v/25 Tasks/One.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadTaskIndexCache(bad); len(got) != 0 {
		t.Fatalf("expected foreign header to be ignored, got %d entries", len(got))
	}
	garbage := filepath.Join(dir, "garbage.tsv")
	if err := os.WriteFile(garbage, []byte(taskIndexCacheHeader+"\nnot-a-number\tx\ty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadTaskIndexCache(garbage); len(got) != 0 {
		t.Fatalf("expected malformed line to be skipped, got %d entries", len(got))
	}
	if got := loadTaskIndexCache(filepath.Join(dir, "missing.tsv")); len(got) != 0 {
		t.Fatalf("expected missing file to be empty, got %d entries", len(got))
	}
	if got := loadTaskIndexCache(""); len(got) != 0 {
		t.Fatalf("expected empty path to be empty, got %d entries", len(got))
	}
}

func TestDefaultTaskIndexCachePath(t *testing.T) {
	t.Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "off")
	if got := DefaultTaskIndexCachePath(); got != "" {
		t.Fatalf("expected off to disable, got %q", got)
	}
	t.Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "/tmp/custom.tsv")
	if got := DefaultTaskIndexCachePath(); got != "/tmp/custom.tsv" {
		t.Fatalf("expected env path, got %q", got)
	}
	t.Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "")
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg")
	if got := DefaultTaskIndexCachePath(); got != "/tmp/xdg/claude-supervisor/task-index-cache.tsv" {
		t.Fatalf("expected XDG path, got %q", got)
	}
}
