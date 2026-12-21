// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// pagesRow is one captured row from scripts/keeper-census.py's page reads.
type pagesRow struct {
	Fn      string            `json:"fn"`
	Name    string            `json:"name"`
	Text    string            `json:"text"`
	FM      string            `json:"fm"`
	Key     string            `json:"key"`
	Heading string            `json:"heading"`
	Dirs    []string          `json:"dirs"`
	Files   map[string]string `json:"files"`
	Want    json.RawMessage   `json:"want"`
}

// TestPagesParity replays the captured Python output for the page reads against
// the Go port. The fixture was captured from the Python by testdata/capture_pages.py
// before this port existed.
func TestPagesParity(t *testing.T) {
	rows := loadPagesRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runPagesRow(t, row) })
	}
	// A trimmed fixture must not pass silently: name the branches the port owes.
	for _, name := range []string{
		"read-existing",
		"read-missing",
		"frontmatter-basic",
		"frontmatter-crlf",
		"frontmatter-unterminated",
		"scalar-plain",
		"scalar-quoted-double",
		"scalar-null-word",
		"scalar-empty-value",
		"links-block",
		"links-goals-block",
		"section-goals-h2",
		"section-goals-eof",
		"section-goals-ends-at-h1",
		"page-dirs-some",
		"page-dirs-empty",
		"sids-primary",
		"sids-metrics",
		"sids-null-in-metrics",
		"scan-basic",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func loadPagesRows(t *testing.T) []pagesRow {
	t.Helper()
	file, err := os.Open("testdata/pages_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []pagesRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row pagesRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("decode fixture row %d: %v", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("fixture is empty")
	}
	return rows
}

func runPagesRow(t *testing.T, row pagesRow) {
	t.Helper()
	switch row.Fn {
	case "_read":
		var want string
		mustUnmarshal(t, row.Want, &want)
		var path string
		if row.Text != "" {
			path = filepath.Join(t.TempDir(), "p.md")
			if err := os.WriteFile(path, []byte(row.Text), 0o600); err != nil {
				t.Fatalf("write page: %v", err)
			}
		} else {
			path = filepath.Join(t.TempDir(), "nope.md")
		}
		if got := Read(path); got != want {
			t.Fatalf("Read = %q, want %q", got, want)
		}
	case "frontmatter", "scalar", "links", "section_links", "session_ids":
		// The text-block frontmatter parsers these rows were captured for were
		// removed when the census moved to vault-api's typed rows. The fixture
		// rows stay as the Python oracle of what those parsers returned.
		t.Skip("text-block parsers removed — pages read vault-api rows")
	case "page_dirs":
		var want []string
		mustUnmarshal(t, row.Want, &want)
		vault := t.TempDir()
		for _, dir := range row.Dirs {
			if err := os.MkdirAll(filepath.Join(vault, dir), 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", dir, err)
			}
		}
		got := PageDirs(vault)
		expected := make([]string, 0, len(want))
		for _, name := range want {
			expected = append(expected, filepath.Join(vault, name))
		}
		if len(got) == 0 && len(expected) == 0 {
			return
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("PageDirs = %v, want %v", got, expected)
		}
	case "scan":
		runScanRow(t, row)
	default:
		t.Fatalf("unknown fn %q", row.Fn)
	}
}

type scanWantPage struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	FM     string   `json:"fm"`
	Sids   []string `json:"sids"`
	Status string   `json:"status"`
	Phase  string   `json:"phase"`
	Goals  []string `json:"goals"`
	Topics []string `json:"topics"`
}

type scanWant struct {
	Pages      []scanWantPage      `json:"pages"`
	BySession  map[string][]string `json:"by_session"`
	ByName     []string            `json:"by_name"`
	GoalTopics map[string][]string `json:"goal_topics"`
}

func runScanRow(t *testing.T, row pagesRow) {
	t.Helper()
	var want scanWant
	mustUnmarshal(t, row.Want, &want)
	vault := t.TempDir()
	for rel, text := range row.Files {
		path := filepath.Join(vault, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	got := fixtureScan(t, vault)
	if len(got.Pages) != len(want.Pages) {
		t.Fatalf("pages = %d, want %d", len(got.Pages), len(want.Pages))
	}
	for i, wantPage := range want.Pages {
		page := got.Pages[i]
		if page.Kind != wantPage.Kind || page.Name != wantPage.Name {
			t.Fatalf("page %d = %s:%s, want %s:%s", i, page.Kind, page.Name, wantPage.Kind, wantPage.Name)
		}
		if !sameStrings(page.Sids, wantPage.Sids) {
			t.Fatalf("page %s sids = %v, want %v", page.Name, page.Sids, wantPage.Sids)
		}
		if page.Status != wantPage.Status || page.Phase != wantPage.Phase {
			t.Fatalf("page %s status/phase = %q/%q, want %q/%q", page.Name, page.Status, page.Phase, wantPage.Status, wantPage.Phase)
		}
		if !sameStrings(page.Goals, wantPage.Goals) {
			t.Fatalf("page %s goals = %v, want %v", page.Name, page.Goals, wantPage.Goals)
		}
		if !sameStrings(page.Topics, wantPage.Topics) {
			t.Fatalf("page %s topics = %v, want %v", page.Name, page.Topics, wantPage.Topics)
		}
	}
	bySession := map[string][]string{}
	for sid, pages := range got.BySession {
		for _, page := range pages {
			bySession[sid] = append(bySession[sid], page.Kind+":"+page.Name)
		}
	}
	if !reflect.DeepEqual(bySession, want.BySession) {
		t.Fatalf("by_session = %v, want %v", bySession, want.BySession)
	}
	byName := make([]string, 0, len(got.ByName))
	for key := range got.ByName {
		byName = append(byName, key.Kind+":"+key.Name)
	}
	sort.Strings(byName)
	wantNames := append([]string(nil), want.ByName...)
	sort.Strings(wantNames)
	if !reflect.DeepEqual(byName, wantNames) {
		t.Fatalf("by_name = %v, want %v", byName, wantNames)
	}
	if !reflect.DeepEqual(got.GoalTopics, want.GoalTopics) {
		t.Fatalf("goal_topics = %v, want %v", got.GoalTopics, want.GoalTopics)
	}
}

func mustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode want: %v", err)
	}
}

func sameStrings(got, want []string) bool {
	if len(got) == 0 && len(want) == 0 {
		return true
	}
	return reflect.DeepEqual(got, want)
}

// TestScanReadsRowFieldsOverPageText serves a row that contradicts the page
// text on disk: the page says completed with one session id, the row says
// in_progress with another. The scan must report the row's values — a local
// parse of the page text would skip the terminal page.
func TestScanReadsRowFieldsOverPageText(t *testing.T) {
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	text := "---\npage_type: task\nstatus: completed\nclaude_session_id: disk-sid\n---\n"
	if err := os.WriteFile(
		filepath.Join(vault, "25 Tasks", "Task A.md"), []byte(text), 0o600,
	); err != nil {
		t.Fatalf("write: %v", err)
	}
	client := &fixtureVaultAPI{
		root: vault, vault: "fixture-vault",
		rows: []pkg.VaultAPIRow{{
			ID:        "Task A",
			Title:     "Task A",
			Path:      "25 Tasks/Task A.md",
			Vault:     "fixture-vault",
			Status:    "in_progress",
			Phase:     "execution",
			SessionID: "row-sid",
		}},
	}
	lister := fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: vault}}
	scan, err := Scan(context.Background(), vault, client, lister)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(scan.Pages) != 1 {
		t.Fatalf("pages = %d, want 1", len(scan.Pages))
	}
	page := scan.Pages[0]
	if page.Status != "in_progress" || page.Phase != "execution" {
		t.Fatalf("status/phase = %q/%q, want row values", page.Status, page.Phase)
	}
	if len(page.Sids) != 1 || page.Sids[0] != "row-sid" {
		t.Fatalf("sids = %v, want [row-sid]", page.Sids)
	}
}

// TestScanKeepsRowWithEmptyPath covers the title fallback: a row the index
// serves without a path is still named from its title and included.
func TestScanKeepsRowWithEmptyPath(t *testing.T) {
	vault := t.TempDir()
	for _, dir := range []string{"23 Topics", "24 Goals", "25 Tasks"} {
		if err := os.MkdirAll(filepath.Join(vault, dir), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	client := &fixtureVaultAPI{
		root: vault, vault: "fixture-vault", rowsKind: "task",
		rows: []pkg.VaultAPIRow{{
			ID:        "task-b",
			Title:     "Task B",
			Vault:     "fixture-vault",
			Status:    "in_progress",
			SessionID: "row-sid",
		}},
	}
	lister := fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: vault}}
	scan, err := Scan(context.Background(), vault, client, lister)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(scan.Pages) != 1 || scan.Pages[0].Name != "Task B" {
		t.Fatalf("pages = %+v, want one page named Task B", scan.Pages)
	}
}
