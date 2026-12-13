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

// subjectFixtureRow is one captured row from scripts/owner.py for of_subject /
// _goal_fallback. The vault tree is rebuilt by writeSubjectVault; `sessions` and
// `loops` are the stubbed probe answers.
type subjectFixtureRow struct {
	Name      string            `json:"name"`
	Fn        string            `json:"fn"`
	Subject   string            `json:"subject"`
	Branch    string            `json:"branch"`
	TopicsDir string            `json:"topics_dir"`
	Sessions  map[string]string `json:"sessions"`
	Loops     map[string]struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"loops"`
	Covers      []string             `json:"covers"`
	DetailExact bool                 `json:"detail_exact"`
	Want        ownershipFixtureWant `json:"want"`
}

// TestOwnershipSubjectParity replays the captured Python output for of_subject
// and its _goal_fallback walk against the Go port.
func TestOwnershipSubjectParity(t *testing.T) {
	file, err := os.Open("testdata/owner_subject_golden.jsonl")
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
		var row subjectFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %d: decode: %v", index, err)
		}
		t.Run(row.Name, func(t *testing.T) {
			vault := t.TempDir()
			writeSubjectVault(t, vault)
			topicsDir := ""
			if row.TopicsDir == "<TOPICS_DIR>" {
				topicsDir = writeBrokenTopics(t)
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
			got := OfSubject(
				context.Background(), probes, vault, row.Subject, row.Branch, "", topicsDir,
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
				detail := normalizeSubjectPath(got.Detail, vault, topicsDir)
				if detail != row.Want.Detail {
					t.Fatalf("detail = %q, want %q", detail, row.Want.Detail)
				}
			} else if got.Detail == "" {
				// The Python's decoder error text is not reproducible byte-for-byte in
				// Go; the row asserts the verdict, reason and loop and that a detail is
				// carried, not its wording.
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

// writeSubjectVault rebuilds the vault tree the Python fixture was captured from.
func writeSubjectVault(t *testing.T, vault string) {
	t.Helper()
	files := map[string][]byte{
		"24 Goals/Alpha.md": []byte("---\nclaude_session_id: s-live\n---\n"),
		"24 Goals/Beta.md":  []byte("---\nstatus: next\n---\n"),
		"24 Goals/Gamma.md": []byte("---\nclaude_session_id: s-live\n---\n"),
		"24 Goals/Delta.md": []byte("---\nclaude_session_id: s-live\n---\n"),
		"24 Goals/Eta.md":   []byte("---\nclaude_session_id: s-live\n---\n"),
		"24 Goals/Corrupt.md": []byte(
			"---\nclaude_session_id: s-live\n---\n\xff\xfe",
		),
		"23 Topics/Lever A.md": []byte(
			"---\nclaude_session_id: t-live\n---\n\n## Goals\n\n- [[Alpha]]\n- [[Beta]]\n",
		),
		"23 Topics/Lever B.md": []byte(
			"---\nclaude_session_id: t-live\n---\n\n## Goals\n\n- [[Gamma]]\n- [[Delta]]\n",
		),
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

// writeBrokenTopics writes a topics folder whose only page is invalid UTF-8.
func writeBrokenTopics(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "topics-broken")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	data := []byte("---\n---\n## Goals\n\n- [[Alpha]]\n\xff\xfe")
	if err := os.WriteFile(filepath.Join(dir, "Broken.md"), data, 0o600); err != nil {
		t.Fatalf("write Broken.md: %v", err)
	}
	return dir
}

// normalizeSubjectPath replaces the temp vault and topics dir with the fixture's
// placeholders.
func normalizeSubjectPath(value, vault, topicsDir string) string {
	value = strings.ReplaceAll(value, vault, "<VAULT>")
	if topicsDir != "" {
		value = strings.ReplaceAll(value, topicsDir, "<TOPICS_DIR>")
	}
	return value
}
