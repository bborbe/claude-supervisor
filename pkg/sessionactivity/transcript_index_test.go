// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionactivity

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The index must pick the same transcript Transcript's per-session glob picks:
// the newest matching `<projects>/<project>/<sid>.jsonl`, ignoring dot-names.
func TestTranscriptIndexMatchesTranscript(t *testing.T) {
	root := t.TempDir()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	older := filepath.Join(root, "-a", sid+".jsonl")
	newer := filepath.Join(root, "-b", sid+".jsonl")
	hiddenProject := filepath.Join(root, ".hidden", sid+".jsonl")
	for _, path := range []string{older, newer, hiddenProject, filepath.Join(root, "-a", "other.jsonl")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	oldTime := time.Now().Add(-time.Hour)
	newTime := time.Now()
	if err := os.Chtimes(older, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes older: %v", err)
	}
	if err := os.Chtimes(newer, newTime, newTime); err != nil {
		t.Fatalf("chtimes newer: %v", err)
	}
	// A session whose only transcript is under a dot-named project must resolve
	// the same way through both (filepath.Glob's `*` matches dot-names too).
	dotSid := "0f8fad5b-d9cb-469f-a165-70867728950e"
	dotOnly := filepath.Join(root, ".hidden", dotSid+".jsonl")
	if err := os.WriteFile(dotOnly, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write dot: %v", err)
	}
	// filepath.Glob's `*` matches a dot-named project too, so the index must
	// agree with Transcript on which of the three is newest.
	if err := os.Chtimes(hiddenProject, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes hidden: %v", err)
	}

	index := newTranscriptIndex(root)

	if got := index.path(sid); got != newer {
		t.Fatalf("index.path = %q, want newest %q", got, newer)
	}
	if got := Transcript(root, sid); got != newer {
		t.Fatalf("Transcript = %q, want %q (index and glob must agree)", got, newer)
	}
	if got, want := index.path(dotSid), Transcript(root, dotSid); got != want || got != dotOnly {
		t.Fatalf("dot project: index=%q Transcript=%q want %q", got, want, dotOnly)
	}
	if got := index.path("missing-sid"); got != "" {
		t.Fatalf("missing sid = %q, want empty", got)
	}
	var nilIndex *transcriptIndex
	if got := nilIndex.path(sid); got != "" {
		t.Fatalf("nil index = %q, want empty", got)
	}
}

// A missing projects dir yields an empty index rather than an error, matching a
// glob that matched nothing.
func TestTranscriptIndexMissingDir(t *testing.T) {
	index := newTranscriptIndex(filepath.Join(t.TempDir(), "does-not-exist"))
	if got := index.path("any"); got != "" {
		t.Fatalf("missing dir path = %q, want empty", got)
	}
}
