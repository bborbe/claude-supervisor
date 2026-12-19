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
	"strconv"
	"strings"
	"testing"
)

// ownershipFixtureRow is one captured row from scripts/owner.py. `files` are the
// worker-manager records to write; `sessions` and `loops` are the stubbed probe
// answers; `want` is the Python's own output.
type ownershipFixtureRow struct {
	Fn       string            `json:"fn"`
	Sid      string            `json:"sid"`
	Subject  string            `json:"subject"`
	Branch   string            `json:"branch"`
	Fm       string            `json:"fm"`
	Vault    string            `json:"vault"`
	Files    map[string]string `json:"files"`
	Sessions map[string]string `json:"sessions"`
	Loops    map[string]struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"loops"`
	Want json.RawMessage `json:"want"`
}

// ownershipFixtureWant is the union of the two want shapes: the Ownership fields
// for of_session/of_page, and subject/branch/reason for registration.
type ownershipFixtureWant struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Session   string `json:"session"`
	Loop      string `json:"loop"`
	SessionID string `json:"session_id"`
	Detail    string `json:"detail"`
	Subject   string `json:"subject"`
	Branch    string `json:"branch"`
}

// TestOwnershipResolveParity replays the captured Python output for
// registration, of_session and of_page against the Go port.
func TestOwnershipResolveParity(t *testing.T) {
	file, err := os.Open("testdata/owner_resolve_golden.jsonl")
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
		var row ownershipFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %d: decode: %v", index, err)
		}
		var want ownershipFixtureWant
		if err := json.Unmarshal(row.Want, &want); err != nil {
			t.Fatalf("row %d: decode want: %v", index, err)
		}
		t.Run(fixtureLabel(index, row), func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range row.Files {
				if writeErr := os.WriteFile(
					filepath.Join(dir, name), []byte(content), 0o600,
				); writeErr != nil {
					t.Fatalf("write %s: %v", name, writeErr)
				}
			}
			probes := OwnershipProbes{
				Registration: func(sid string) (string, string, string) {
					return ManagerRegistrationIn(dir, sid)
				},
				SessionVerdict: func(_ context.Context, sid string) (string, error) {
					return row.Sessions[sid], nil
				},
				LoopState: func(_ context.Context, subject, branch, _ string) (string, string, error) {
					if loop, ok := row.Loops[subject+"|"+branch]; ok {
						return loop.State, loop.Detail, nil
					}
					return LoopStateNone, "", nil
				},
			}
			switch row.Fn {
			case "registration":
				subject, branch, reason := ManagerRegistrationIn(dir, row.Sid)
				if subject != want.Subject {
					t.Fatalf("subject = %q, want %q", subject, want.Subject)
				}
				if branch != want.Branch {
					t.Fatalf("branch = %q, want %q", branch, want.Branch)
				}
				if got := normalizeManagerDir(reason, dir); got != want.Reason {
					t.Fatalf("reason = %q, want %q", got, want.Reason)
				}
			case "of_session":
				got := OfSession(context.Background(), probes, row.Sid, row.Subject, row.Branch)
				assertOwnership(t, got, want, dir)
			case "of_page":
				// The fixture records the page TEXT the Python read. vault-api now
				// performs that parse, so the port takes the typed fact; the fold is
				// applied here with the same helper the index uses, which keeps the
				// golden row's session_id assertion meaningful.
				got := OfPage(
					context.Background(),
					probes,
					fixturePageSessionID(row.Fm),
					row.Subject,
					row.Branch,
					row.Vault,
				)
				assertOwnership(t, got, want, dir)
			default:
				t.Fatalf("unknown fn %q", row.Fn)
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

// assertOwnership compares a Go Ownership against the captured Python output.
func assertOwnership(
	t *testing.T,
	got Ownership,
	want ownershipFixtureWant,
	managerDir string,
) {
	t.Helper()
	if got.Verdict != want.Verdict {
		t.Fatalf("verdict = %q, want %q", got.Verdict, want.Verdict)
	}
	if got.Reason != want.Reason {
		t.Fatalf("reason = %q, want %q", got.Reason, want.Reason)
	}
	if got.Session != want.Session {
		t.Fatalf("session = %q, want %q", got.Session, want.Session)
	}
	if got.Loop != want.Loop {
		t.Fatalf("loop = %q, want %q", got.Loop, want.Loop)
	}
	if got.SessionID != want.SessionID {
		t.Fatalf("session_id = %q, want %q", got.SessionID, want.SessionID)
	}
	if detail := normalizeManagerDir(got.Detail, managerDir); detail != want.Detail {
		t.Fatalf("detail = %q, want %q", detail, want.Detail)
	}
}

// normalizeManagerDir replaces the temp manager dir with the fixture's placeholder.
func normalizeManagerDir(value, managerDir string) string {
	return strings.ReplaceAll(value, managerDir, "<MANAGER_DIR>")
}

// fixtureLabel names a subtest by row number, function and the input that
// distinguishes it.
func fixtureLabel(index int, row ownershipFixtureRow) string {
	parts := []string{row.Fn}
	switch row.Fn {
	case "registration":
		parts = append(parts, row.Sid)
	case "of_session":
		parts = append(parts, "sid="+orNone(row.Sid), "subject="+orNone(row.Subject))
	case "of_page":
		parts = append(parts, "subject="+orNone(row.Subject))
	}
	return strings.Join(append([]string{strconv.Itoa(index)}, parts...), "-")
}

func orNone(value string) string {
	if value == "" {
		return "none"
	}
	return value
}

// fixturePageSessionID folds a captured fixture's raw frontmatter block to the
// session id the page records, the way vault-api's row projection does: every
// spelling of "no id recorded" answers "".
func fixturePageSessionID(block string) string {
	value := ""
	for _, line := range strings.Split(block, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "claude_session_id:"); ok {
			value = strings.Trim(strings.TrimSpace(rest), `"'`)
			break
		}
	}
	for _, empty := range []string{"", "[]", "null", "~"} {
		if strings.EqualFold(value, empty) {
			return ""
		}
	}
	return value
}
