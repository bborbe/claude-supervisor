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

type keeperOwnWant struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Session   string `json:"session"`
	Loop      string `json:"loop"`
	SessionID string `json:"session_id"`
	Detail    string `json:"detail"`
}

type keeperFellWant struct {
	Goal string        `json:"goal"`
	Own  keeperOwnWant `json:"own"`
}

type keeperWant struct {
	Tier string           `json:"tier"`
	Own  *keeperOwnWant   `json:"own"`
	Fell []keeperFellWant `json:"fell"`
}

type keeperFixtureRow struct {
	Name        string            `json:"name"`
	Fn          string            `json:"fn"`
	Goals       []string          `json:"goals"`
	TaskTopics  []string          `json:"task_topics"`
	Goal        string            `json:"goal"`
	TopicsDir   string            `json:"topics_dir"`
	DetailExact bool              `json:"detail_exact"`
	Sessions    map[string]string `json:"sessions"`
	Loops       map[string]struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"loops"`
	Want keeperWant `json:"want"`
}

func TestOwnershipKeeperParity(t *testing.T) {
	file, err := os.Open("testdata/owner_keeper_golden.jsonl")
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
		var row keeperFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %d: decode: %v", index, err)
		}
		t.Run(row.Name, func(t *testing.T) {
			vault := t.TempDir()
			writeKeeperVault(t, vault)
			topicsDir := ""
			if row.TopicsDir == "<BROKEN>" {
				topicsDir = writeBrokenKeeperTopics(t)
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
				PageLister: fakeKeeperPageLister{
					vaultName: filepath.Base(vault),
					rows:      keeperPageRows(),
				},
			}
			switch row.Fn {
			case "keeper_detail":
				tier, own, fell := KeeperDetail(
					context.Background(), probes, vault, row.Goals, row.TaskTopics, "", topicsDir,
				)
				assertKeeper(t, tier, own, fell, row.Want, topicsDir, row.DetailExact)
			case "keeper_for":
				tier := KeeperFor(
					context.Background(), probes, vault, row.Goals, row.TaskTopics, "", topicsDir,
				)
				if tier != row.Want.Tier {
					t.Fatalf("tier = %q, want %q", tier, row.Want.Tier)
				}
			case "keeper_above":
				tier, own := KeeperAbove(context.Background(), probes, vault, row.Goal, topicsDir)
				assertKeeper(t, tier, own, nil, keeperWant{Tier: row.Want.Tier, Own: row.Want.Own}, topicsDir, row.DetailExact)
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

func assertKeeper(
	t *testing.T,
	tier string,
	own *Ownership,
	fell []FellThrough,
	want keeperWant,
	topicsDir string,
	detailExact bool,
) {
	t.Helper()
	if tier != want.Tier {
		t.Fatalf("tier = %q, want %q", tier, want.Tier)
	}
	if (own == nil) != (want.Own == nil) {
		t.Fatalf("own nil = %v, want nil = %v", own == nil, want.Own == nil)
	}
	if own != nil {
		assertKeeperOwn(t, *own, *want.Own, topicsDir, detailExact)
	}
	if len(fell) != len(want.Fell) {
		t.Fatalf("fell len = %d, want %d", len(fell), len(want.Fell))
	}
	for i := range fell {
		if fell[i].Goal != want.Fell[i].Goal {
			t.Fatalf("fell[%d].goal = %q, want %q", i, fell[i].Goal, want.Fell[i].Goal)
		}
		assertKeeperOwn(t, fell[i].Own, want.Fell[i].Own, topicsDir, detailExact)
	}
}

func assertKeeperOwn(
	t *testing.T,
	got Ownership,
	want keeperOwnWant,
	topicsDir string,
	detailExact bool,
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
	if detailExact {
		detail := got.Detail
		if topicsDir != "" {
			detail = strings.ReplaceAll(detail, topicsDir, "<BROKEN>")
		}
		if detail != want.Detail {
			t.Fatalf("detail = %q, want %q", detail, want.Detail)
		}
	}
}

// fakeKeeperPageLister stands in for vault-api: it answers the session id each
// temp-vault page records, so PageOwnership reads the fixture rather than a live
// index. Paths are relative to the vault root, as vault-api reports them.
type fakeKeeperPageLister struct {
	vaultName string
	rows      map[string]string
}

func (f fakeKeeperPageLister) ListAll(_ context.Context, _ string) ([]VaultAPIRow, error) {
	out := make([]VaultAPIRow, 0, len(f.rows))
	for path, sid := range f.rows {
		out = append(out, VaultAPIRow{Vault: f.vaultName, Path: path, SessionID: sid})
	}
	return out, nil
}

func keeperPageRows() map[string]string {
	return map[string]string{
		"24 Goals/Alpha.md":    "s-live",
		"24 Goals/Beta.md":     "",
		"24 Goals/Gamma.md":    "s-live",
		"24 Goals/Delta.md":    "s-live",
		"23 Topics/Lever A.md": "t-live",
		"23 Topics/Lever B.md": "t-live",
	}
}

func writeKeeperVault(t *testing.T, vault string) {
	t.Helper()
	files := map[string]string{
		"24 Goals/Alpha.md":    "---\nclaude_session_id: s-live\n---\n",
		"24 Goals/Beta.md":     "---\nstatus: next\n---\n",
		"24 Goals/Gamma.md":    "---\nclaude_session_id: s-live\n---\n",
		"24 Goals/Delta.md":    "---\nclaude_session_id: s-live\n---\n",
		"23 Topics/Lever A.md": "---\nclaude_session_id: t-live\n---\n\n## Goals\n\n- [[Beta]]\n",
		"23 Topics/Lever B.md": "---\nclaude_session_id: t-live\n---\n\n## Goals\n\n- [[Delta]]\n",
	}
	for rel, content := range files {
		path := filepath.Join(vault, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

func writeBrokenKeeperTopics(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "topics-broken")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(dir, "Broken.md"),
		[]byte("---\n---\n## Goals\n\n- [[Beta]]\n\xff\xfe"), 0o600,
	); err != nil {
		t.Fatalf("write Broken.md: %v", err)
	}
	return dir
}
