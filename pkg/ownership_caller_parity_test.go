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

// callerFixtureRow is one captured row from scripts/owner.py for of_caller. The
// vault tree is rebuilt by writeCallerVault; the page session ids are served by
// fixturePageLister, which is what vault-api would answer for that tree.
type callerFixtureRow struct {
	Name        string               `json:"name"`
	SID         string               `json:"sid"`
	Subject     string               `json:"subject"`
	Branch      string               `json:"branch"`
	Directory   string               `json:"directory"`
	ReasonExact bool                 `json:"reason_exact"`
	DetailExact bool                 `json:"detail_exact"`
	Want        ownershipFixtureWant `json:"want"`
}

// TestOwnershipCallerParity replays the captured Python output for of_caller
// against the Go port.
func TestOwnershipCallerParity(t *testing.T) {
	file, err := os.Open("testdata/owner_caller_golden.jsonl")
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
		var row callerFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %d: decode: %v", index, err)
		}
		t.Run(row.Name, func(t *testing.T) {
			vault := t.TempDir()
			writeCallerVault(t, vault)
			probes := OwnershipProbes{PageLister: callerPageLister(vault)}
			got := OfCaller(
				context.Background(), probes, row.SID, vault, row.Subject, row.Branch, row.Directory,
			)
			if got.Verdict != row.Want.Verdict {
				t.Fatalf("verdict = %q, want %q", got.Verdict, row.Want.Verdict)
			}
			if row.ReasonExact && got.Reason != row.Want.Reason {
				t.Fatalf("reason = %q, want %q", got.Reason, row.Want.Reason)
			}
			if !row.ReasonExact {
				prefix := strings.ReplaceAll(row.Want.Reason, "<VAULT>", vault)
				prefix = strings.SplitN(prefix, " (", 2)[0]
				if !strings.HasPrefix(got.Reason, prefix+" (") {
					t.Fatalf("reason = %q, want prefix %q", got.Reason, prefix+" (")
				}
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
				if detail != row.Want.Detail {
					t.Fatalf("detail = %q, want %q", detail, row.Want.Detail)
				}
			} else if got.Detail == "" {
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

// callerPageLister serves what vault-api would answer for the caller vault
// tree: the page session ids the Python read from disk, and NO row for Corrupt,
// whose bytes are not UTF-8.
func callerPageLister(vault string) OwnershipPageLister {
	return &fakeOwnershipPageLister{
		vault: filepath.Base(vault),
		rows: map[string][]VaultAPIRow{
			"goal": {
				{Path: "24 Goals/Alpha.md", SessionID: "6652d133-41b3-4994-9a38-82586f273684"},
				{Path: "24 Goals/Beta.md", SessionID: ""},
				{Path: "24 Goals/Other.md", SessionID: "aaaa-bbbb"},
			},
			"topic": {
				{Path: "23 Topics/Lever A.md", SessionID: "t-live"},
			},
		},
	}
}

// writeCallerVault rebuilds the vault tree the of_caller fixture was captured
// from.
func writeCallerVault(t *testing.T, vault string) {
	t.Helper()
	files := map[string][]byte{
		"24 Goals/Alpha.md":    []byte("---\nclaude_session_id: 6652d133-41b3-4994-9a38-82586f273684\n---\n"),
		"24 Goals/Beta.md":     []byte("---\nstatus: next\n---\n"),
		"24 Goals/Corrupt.md":  []byte("---\nclaude_session_id: 6652d133-41b3-4994-9a38-82586f273684\n---\n\xff\xfe"),
		"24 Goals/Other.md":    []byte("---\nclaude_session_id: aaaa-bbbb\n---\n"),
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
