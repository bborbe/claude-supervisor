// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writePredispatchPage(t *testing.T, dir, rel string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("---\nstatus: completed\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTaskIndexResolvesArchivedPages(t *testing.T) {
	dir := t.TempDir()
	writePredispatchPage(t, dir, "Live.md")
	writePredispatchPage(t, dir, "archive/2026/12/01/Done.md")

	index := taskIndex(dir)
	if got := index["live.md"]; got != "Live.md" {
		t.Fatalf("live page maps to %q, want Live.md", got)
	}
	if got := index["done.md"]; got != "archive/2026/12/01/Done.md" {
		t.Fatalf("archived page maps to %q, want archive/2026/12/01/Done.md", got)
	}
	wantArchived := filepath.Join(dir, "archive", "2026", "12", "01", "Done.md")
	if got := resolveTaskFile(dir, "Done", index); got != wantArchived {
		t.Fatalf("resolveTaskFile(Done) = %q, want %q", got, wantArchived)
	}

	// A live page of the same name wins over the archived copy.
	writePredispatchPage(t, dir, "Done.md")
	index = taskIndex(dir)
	if got := index["done.md"]; got != "Done.md" {
		t.Fatalf("live page must win over archive, got %q", got)
	}
	if got := resolveTaskFile(dir, "Done", index); got != filepath.Join(dir, "Done.md") {
		t.Fatalf("resolveTaskFile(Done) = %q, want the live page", got)
	}

	var stderr bytes.Buffer
	writeIndex := tasksIndexForWrite(context.Background(), dir, &stderr)
	if got := writeIndex["done.md"]; got != "Done.md" {
		t.Fatalf("tasksIndexForWrite(done.md) = %q, want Done.md", got)
	}

	// A vault with no archive folder keeps the live-only behaviour.
	plain := t.TempDir()
	writePredispatchPage(t, plain, "Only.md")
	plainIndex := taskIndex(plain)
	if got := plainIndex["only.md"]; got != "Only.md" {
		t.Fatalf("plain vault maps only.md to %q, want Only.md", got)
	}
	if _, ok := plainIndex["archive"]; ok {
		t.Fatal("plain vault index must not carry an archive entry")
	}
}

func TestTasksIndexForWriteResolvesArchivedPages(t *testing.T) {
	dir := t.TempDir()
	writePredispatchPage(t, dir, "archive/2026/12/01/Archived.md")
	var stderr bytes.Buffer
	index := tasksIndexForWrite(context.Background(), dir, &stderr)
	if got := index["archived.md"]; got != "archive/2026/12/01/Archived.md" {
		t.Fatalf("tasksIndexForWrite(archived.md) = %q, want archive/2026/12/01/Archived.md", got)
	}
	if got := resolveTaskFile(dir, "Archived", index); got != filepath.Join(
		dir, "archive", "2026", "12", "01", "Archived.md",
	) {
		t.Fatalf("resolveTaskFile(Archived) = %q, want the archived page", got)
	}
}

func TestDeriveVerdictNamesArchivedIndexUsesBaseTitle(t *testing.T) {
	parsed := newJSONObject()
	parsed.set("Archived.md", map[string]any{"verdict": "approve"})
	index := map[string]string{"archived.md": "archive/2026/12/01/Archived.md"}
	out, refusal, renamed := deriveVerdictNames(parsed, index, false, io.Discard)
	if refusal != "" {
		t.Fatalf("unexpected refusal %q", refusal)
	}
	if !out.has("Archived") {
		t.Fatalf("archived page must re-key to its base title Archived, got keys %v", out.keys)
	}
	if out.has("archive/2026/12/01/Archived") {
		t.Fatal("the archive path must not become the verdict key")
	}
	if renamed["Archived"] != "Archived.md" {
		t.Fatalf("renamed = %v, want Archived -> Archived.md", renamed)
	}
}
