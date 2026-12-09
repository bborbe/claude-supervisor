// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type unclaimableFixture struct {
	Rows struct {
		Found []struct {
			File           string `json:"file"`
			TaskIdentifier string `json:"task_identifier"`
			TaskType       string `json:"task_type"`
			Status         string `json:"status"`
			Touched        string `json:"touched"`
		} `json:"found"`
		Order   []string `json:"order"`
		Recent  []string `json:"recent"`
		Undated []string `json:"undated"`
	} `json:"rows"`
	Frontmatter []struct {
		File   string            `json:"file"`
		Fields map[string]string `json:"fields"`
	} `json:"frontmatter"`
	WindowDate []struct {
		Fields map[string]string `json:"fields"`
		Window string            `json:"window"`
	} `json:"window_date"`
}

func loadUnclaimableFixture(t *testing.T) unclaimableFixture {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "testdata", "fleet-sweep", "unclaimable_tasks.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture unclaimableFixture
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

// unclaimableFixtureFiles is the tree capture.py built.
var unclaimableFixtureFiles = map[string]string{
	"Recent Task.md": "---\ntask_type: build-fix\ntask_identifier: 11111111\n" +
		"status: backlog\ncreated_date: 2026-12-01T10:00:00Z\n---\n",
	"Old Task.md": "---\ntask_type: pr-review\ntask_identifier: 22222222\n" +
		"status: next\ncreated_date: 2026-10-01\n---\n",
	"Job Started.md": "---\ntask_type: github-release\ntask_identifier: 33333333\n" +
		"status: backlog\njob_started_at: 2026-12-05\n---\n",
	"Undated Task.md": "---\ntask_type: dark-factory-implement\ntask_identifier: 44444444\n" +
		"status: todo\n---\n",
	"Claimed Task.md": "---\ntask_type: build-fix\ntarget_vault: private-agent\n" +
		"created_date: 2026-12-01\n---\n",
	"No Task Type.md":   "---\nstatus: next\ncreated_date: 2026-12-01\n---\n",
	"No Frontmatter.md": "nothing here\n",
	"Quoted Values.md": "---\ntask_type: \"build-fix\"\ntask_identifier: '55555555'\n" +
		"status: \"next\"\ncreated_date: \"2026-12-02\"\n---\n",
}

func writeUnclaimableTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range unclaimableFixtureFiles {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return root
}

func TestUnclaimableFrontmatter(t *testing.T) {
	root := writeUnclaimableTree(t)
	for _, row := range loadUnclaimableFixture(t).Frontmatter {
		fields, ok := UnclaimableFrontmatter(filepath.Join(root, row.File))
		if !ok {
			t.Errorf("%s: unreadable", row.File)
			continue
		}
		if len(fields) != len(row.Fields) {
			t.Errorf("%s: fields = %v, want %v", row.File, fields, row.Fields)
			continue
		}
		for key, want := range row.Fields {
			if fields[key] != want {
				t.Errorf("%s: %s = %q, want %q", row.File, key, fields[key], want)
			}
		}
	}
}

func TestUnclaimableWindowDate(t *testing.T) {
	for _, row := range loadUnclaimableFixture(t).WindowDate {
		if got := UnclaimableWindowDate(row.Fields); got != row.Window {
			t.Errorf("window(%v) = %q, want %q", row.Fields, got, row.Window)
		}
	}
}

// TestRunUnclaimableTasksRendersTheSection pins the end-to-end output the digest pastes:
// the header, the counts line and the exit code. The parser tests above cover the
// per-field rules; this covers the render the Python suite also asserted.
func TestRunUnclaimableTasksRendersTheSection(t *testing.T) {
	root := writeUnclaimableTree(t)
	var stdout, stderr bytes.Buffer

	code := RunUnclaimableTasks(t.Context(), UnclaimableConfig{
		Since: "2026-11-01",
		Limit: 10,
		Roots: []string{root},
	}, &stdout, &stderr)
	if code != UnclaimableExitOK {
		t.Fatalf("exit = %d, want %d (stderr %q)", code, UnclaimableExitOK, stderr.String())
	}
	out := stdout.String()
	if !strings.HasPrefix(out, "unclaimable:\n") {
		t.Errorf("output does not open with the section header: %q", out)
	}
	if !strings.Contains(out, "recent: 3 (since 2026-11-01)") {
		t.Errorf("counts line missing or wrong: %q", out)
	}
	if !strings.Contains(out, "undated: 1") {
		t.Errorf("undated count missing: %q", out)
	}
}

func TestRunUnclaimableTasksJSONEnvelope(t *testing.T) {
	root := writeUnclaimableTree(t)
	var stdout, stderr bytes.Buffer

	code := RunUnclaimableTasks(t.Context(), UnclaimableConfig{
		Since: "2026-11-01",
		Limit: 10,
		Roots: []string{root},
		JSON:  true,
	}, &stdout, &stderr)
	if code != UnclaimableExitOK {
		t.Fatalf("exit = %d, want %d", code, UnclaimableExitOK)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, stdout.String())
	}
	for _, key := range []string{"since", "all_time", "recent", "undated", "unreadable", "rows"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("envelope is missing %q", key)
		}
	}
}

// TestUnclaimableScanReportsCancellation pins the false-clean guard: a cancelled walk
// must be reported as cancelled so the caller renders UNKNOWN instead of a count of
// whatever it happened to reach.
func TestUnclaimableScanReportsCancellation(t *testing.T) {
	root := writeUnclaimableTree(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, _, cancelled := UnclaimableScan(ctx, []string{root})
	if !cancelled {
		t.Fatal("a cancelled scan reported complete — it would render a partial count as clean")
	}
}

func TestUnclaimableScan(t *testing.T) {
	fixture := loadUnclaimableFixture(t)
	root := writeUnclaimableTree(t)
	found, unreadable, cancelled := UnclaimableScan(t.Context(), []string{root})
	if cancelled {
		t.Fatal("an uncancelled scan reported cancelled")
	}
	if unreadable != 0 {
		t.Fatalf("unreadable = %d, want 0", unreadable)
	}

	order := make([]string, 0, len(found))
	for _, row := range found {
		order = append(order, row.File)
	}
	if len(order) != len(fixture.Rows.Order) {
		t.Fatalf("order = %v, want %v", order, fixture.Rows.Order)
	}
	for index, want := range fixture.Rows.Order {
		if order[index] != want {
			t.Errorf("order[%d] = %q, want %q", index, order[index], want)
		}
	}

	recent := make([]string, 0)
	undated := make([]string, 0)
	for _, row := range found {
		if row.Touched == "" {
			undated = append(undated, row.File)
			continue
		}
		if row.Touched >= "2026-11-01" {
			recent = append(recent, row.File)
		}
	}
	if len(recent) != len(fixture.Rows.Recent) {
		t.Errorf("recent = %v, want %v", recent, fixture.Rows.Recent)
	}
	if len(undated) != len(fixture.Rows.Undated) {
		t.Errorf("undated = %v, want %v", undated, fixture.Rows.Undated)
	}
}
