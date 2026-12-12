// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pageOwnershipFixtureRow is one captured row from scripts/owner.py for
// _page_ownership. The vault tree is rebuilt by writePageOwnershipVault.
type pageOwnershipFixtureRow struct {
	Name      string            `json:"name"`
	Fn        string            `json:"fn"`
	Subject   string            `json:"subject"`
	Branch    string            `json:"branch"`
	Directory string            `json:"directory"`
	Sessions  map[string]string `json:"sessions"`
	Loops     map[string]struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"loops"`
	DetailExact bool                 `json:"detail_exact"`
	Want        ownershipFixtureWant `json:"want"`
}

// TestOwnershipPageOwnershipParity replays the captured Python output for
// _page_ownership against the Go port.
func TestOwnershipPageOwnershipParity(t *testing.T) {
	file, err := os.Open("testdata/owner_page_ownership_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	index := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		index++
		var row pageOwnershipFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %d: decode: %v", index, err)
		}
		t.Run(row.Name, func(t *testing.T) {
			vault := t.TempDir()
			writePageOwnershipVault(t, vault)
			dirFile := writeNotADirectory(t)
			directory := ""
			if row.Directory == "<DIRFILE>" {
				directory = dirFile
			}
			probes := OwnershipProbes{
				SessionVerdict: func(_ context.Context, sid string) (string, error) {
					return row.Sessions[sid], nil
				},
				LoopState: func(_ context.Context, subject, branch, _ string) (string, string, error) {
					if loop, ok := row.Loops[subject+"|"+branch]; ok {
						return loop.State, loop.Detail, nil
					}
					return LoopStateNone, "", nil
				},
				// The Python read each page's frontmatter itself. vault-api does
				// that now, so the harness serves the rows it would answer for the
				// tree it just wrote — including no row for Corrupt, whose bytes
				// are not UTF-8.
				PageLister: fixturePageLister(vault),
			}
			got := PageOwnership(
				context.Background(), probes, vault, row.Subject, row.Branch, directory,
			)
			if got.Verdict != row.Want.Verdict {
				t.Fatalf("verdict = %q, want %q", got.Verdict, row.Want.Verdict)
			}
			if got.Reason != row.Want.Reason {
				t.Fatalf("reason = %q, want %q", got.Reason, row.Want.Reason)
			}
			if got.Session != row.Want.Session {
				t.Fatalf("session = %q, want %q", got.Session, row.Want.Session)
			}
			if got.Loop != row.Want.Loop {
				t.Fatalf("loop = %q, want %q", got.Loop, row.Want.Loop)
			}
			if got.SessionID != row.Want.SessionID {
				t.Fatalf("session_id = %q, want %q", got.SessionID, row.Want.SessionID)
			}
			if row.DetailExact {
				detail := strings.ReplaceAll(got.Detail, vault, "<VAULT>")
				detail = strings.ReplaceAll(detail, dirFile, "<DIRFILE>")
				if detail != row.Want.Detail {
					t.Fatalf("detail = %q, want %q", detail, row.Want.Detail)
				}
			} else if got.Detail == "" {
				// `unreadable-page` is the one row whose detail cannot be
				// reproduced: the Python said "invalid UTF-8" because it read the
				// bytes, and this port no longer does — the page is unreadable
				// here because the index serves no row for it. The verdict,
				// reason, loop and session are still asserted above; the detail
				// only has to carry the cause.
				t.Fatal("detail is empty; want a non-empty unreadable reason")
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if index == 0 {
		t.Fatal("fixture is empty")
	}
}

// writePageOwnershipVault rebuilds the vault tree the Python fixture was
// captured from.
func writePageOwnershipVault(t *testing.T, vault string) {
	t.Helper()
	files := map[string][]byte{
		"24 Goals/Alpha.md": []byte("---\nclaude_session_id: s-live\n---\n"),
		"24 Goals/Beta.md":  []byte("---\nstatus: next\n---\n"),
		"24 Goals/Corrupt.md": []byte(
			"---\nclaude_session_id: s-live\n---\n\xff\xfe",
		),
		"23 Topics/Lever A.md": []byte("---\nclaude_session_id: t-live\n---\n"),
	}
	for rel, data := range files {
		path := filepath.Join(vault, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

// writeNotADirectory writes a regular file, used as a directory override that
// cannot be listed.
func writeNotADirectory(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notadir")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("write notadir: %v", err)
	}
	return path
}
