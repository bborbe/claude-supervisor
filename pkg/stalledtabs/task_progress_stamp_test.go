// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTaskProgressStampFastPathAndFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "My Task.md")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 24, 0, 30, 0, 0, time.UTC)
	if err := os.Chtimes(path, want, want); err != nil {
		t.Fatal(err)
	}

	// Exact name answers from one stat.
	stamp := taskProgressStamp(Options{Dir: dir, Task: "My Task"})
	if stamp == nil || int64(*stamp) != want.Unix() {
		t.Fatalf("exact-name stamp = %v, want %d", stamp, want.Unix())
	}
	// A differently-cased task name falls back to the case-insensitive scan.
	stamp = taskProgressStamp(Options{Dir: dir, Task: "my task"})
	if stamp == nil || int64(*stamp) != want.Unix() {
		t.Fatalf("case-insensitive stamp = %v, want %d", stamp, want.Unix())
	}
	// A task with no page is nil, not a stale value.
	if got := taskProgressStamp(Options{Dir: dir, Task: "Absent"}); got != nil {
		t.Fatalf("absent task stamp = %v, want nil", got)
	}
}
