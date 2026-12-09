// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type expiredDeferFixture struct {
	Expired []struct {
		Case      string  `json:"case"`
		Block     string  `json:"block"`
		DeferDate *string `json:"defer_date"`
	} `json:"expired"`
	Scan struct {
		Rows []struct {
			Path      string `json:"path"`
			DeferDate string `json:"defer_date"`
		} `json:"rows"`
		Problems []string `json:"problems"`
	} `json:"scan"`
	Frontmatter []struct {
		File  string  `json:"file"`
		Block *string `json:"block"`
	} `json:"frontmatter"`
}

func loadExpiredDeferFixture(t *testing.T) expiredDeferFixture {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "testdata", "fleet-sweep", "expired_defer.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture expiredDeferFixture
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

func expiredDeferTestToday(t *testing.T) time.Time {
	t.Helper()
	return time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
}

func TestExpiredDeferExpired(t *testing.T) {
	today := expiredDeferTestToday(t)
	for _, row := range loadExpiredDeferFixture(t).Expired {
		want := ""
		if row.DeferDate != nil {
			want = *row.DeferDate
		}
		if got := ExpiredDeferExpired(row.Block, today); got != want {
			t.Errorf("%s: expired = %q, want %q", row.Case, got, want)
		}
	}
}

// expiredDeferFixtureFiles is the tree capture.py built. The fixture pins the Python's
// answer over it; the content lives here because a JSON fixture cannot carry a
// directory.
var expiredDeferFixtureFiles = map[string]string{
	"Expired Task.md":     "---\nstatus: in_progress\ndefer_date: 2026-12-01\n---\n\nbody\n",
	"Future Task.md":      "---\nstatus: in_progress\ndefer_date: 2026-12-31\n---\n",
	"No Frontmatter.md":   "no frontmatter here\n",
	"Not Markdown.txt":    "status: in_progress\ndefer_date: 2026-12-01\n",
	"nested/Deep Task.md": "---\nstatus: in_progress\ndefer_date: 2026-11-15\n---\n",
}

func writeExpiredDeferTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for relative, body := range expiredDeferFixtureFiles {
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return root
}

func TestExpiredDeferScan(t *testing.T) {
	fixture := loadExpiredDeferFixture(t)
	root := writeExpiredDeferTree(t)
	rows, problems := ExpiredDeferScan(
		t.Context(), []string{root, filepath.Join(root, "missing")}, expiredDeferTestToday(t))

	got := make([]map[string]string, 0, len(rows))
	for _, row := range rows {
		relative, err := filepath.Rel(root, row.Path)
		if err != nil {
			t.Fatalf("rel: %v", err)
		}
		got = append(got, map[string]string{"path": relative, "defer_date": row.DeferDate})
	}
	sort.Slice(got, func(i, j int) bool { return got[i]["path"] < got[j]["path"] })

	if len(got) != len(fixture.Scan.Rows) {
		t.Fatalf("rows = %v, want %v", got, fixture.Scan.Rows)
	}
	for index, want := range fixture.Scan.Rows {
		if got[index]["path"] != want.Path || got[index]["defer_date"] != want.DeferDate {
			t.Errorf("row %d = %v, want %s/%s", index, got[index], want.Path, want.DeferDate)
		}
	}

	normalised := make([]string, 0, len(problems))
	for _, problem := range problems {
		normalised = append(normalised, strings.ReplaceAll(problem, root, "<root>"))
	}
	if len(normalised) != len(fixture.Scan.Problems) {
		t.Fatalf("problems = %v, want %v", normalised, fixture.Scan.Problems)
	}
	for index, want := range fixture.Scan.Problems {
		if normalised[index] != want {
			t.Errorf("problem %d = %q, want %q", index, normalised[index], want)
		}
	}
}

// TestExpiredDeferScanTreatsACancellationAsAProblem pins the false-clean guard: an
// interrupted scan must report a problem (so the caller prints `UNKNOWN (read failed)`
// and exits 3), never a complete count of whatever it reached.
func TestExpiredDeferScanTreatsACancellationAsAProblem(t *testing.T) {
	root := writeExpiredDeferTree(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, problems := ExpiredDeferScan(ctx, []string{root}, expiredDeferTestToday(t))
	if len(problems) == 0 {
		t.Fatal("a cancelled scan reported no problem — it would render a false clean count")
	}
}

// TestExpiredDeferScanFollowsASymlinkedRoot pins the second false-clean guard: a root
// that IS a symlink to a directory passes the IsDir guard but WalkDir will not descend
// into it, so an unresolved walk reports zero rows and zero problems.
func TestExpiredDeferScanFollowsASymlinkedRoot(t *testing.T) {
	real := writeExpiredDeferTree(t)
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	rows, problems := ExpiredDeferScan(t.Context(), []string{link}, expiredDeferTestToday(t))
	if len(problems) != 0 {
		t.Fatalf("problems = %v, want none", problems)
	}
	if len(rows) == 0 {
		t.Fatal("a symlinked root produced zero rows — a silent expired-defer=0")
	}
	for _, row := range rows {
		if !strings.HasPrefix(row.Path, link) {
			t.Errorf("row path %q does not sit under the root the caller passed", row.Path)
		}
	}
}

func TestExpiredDeferFrontmatter(t *testing.T) {
	root := writeExpiredDeferTree(t)
	for _, row := range loadExpiredDeferFixture(t).Frontmatter {
		block, err := expiredDeferFrontmatter(filepath.Join(root, row.File))
		if err != nil {
			t.Fatalf("%s: %v", row.File, err)
		}
		got := ""
		ok := block != nil
		if ok {
			got = *block
		}
		if (row.Block != nil) != ok {
			t.Errorf("%s: present = %v, want %v", row.File, ok, row.Block != nil)
			continue
		}
		if ok && got != *row.Block {
			t.Errorf("%s: block = %q, want %q", row.File, got, *row.Block)
		}
	}
}
