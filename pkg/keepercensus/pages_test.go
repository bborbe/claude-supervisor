// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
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
	case "frontmatter":
		var want string
		mustUnmarshal(t, row.Want, &want)
		if got := Frontmatter(row.Text); got != want {
			t.Fatalf("Frontmatter = %q, want %q", got, want)
		}
	case "scalar":
		var want string
		mustUnmarshal(t, row.Want, &want)
		if got := Scalar(row.FM, row.Key); got != want {
			t.Fatalf("Scalar(%q) = %q, want %q", row.Key, got, want)
		}
	case "links":
		var want []string
		mustUnmarshal(t, row.Want, &want)
		got := Links(row.FM, row.Key)
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Links(%q) = %v, want %v", row.Key, got, want)
		}
	case "section_links":
		var want []string
		mustUnmarshal(t, row.Want, &want)
		got := SectionLinks(row.Text, row.Heading)
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SectionLinks(%q) = %v, want %v", row.Heading, got, want)
		}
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
	case "session_ids":
		var want []string
		mustUnmarshal(t, row.Want, &want)
		got := SessionIDs(row.FM)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SessionIDs = %v, want %v", got, want)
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
	got := Scan(vault)
	if len(got.Pages) != len(want.Pages) {
		t.Fatalf("pages = %d, want %d", len(got.Pages), len(want.Pages))
	}
	for i, wantPage := range want.Pages {
		page := got.Pages[i]
		if page.Kind != wantPage.Kind || page.Name != wantPage.Name {
			t.Fatalf("page %d = %s:%s, want %s:%s", i, page.Kind, page.Name, wantPage.Kind, wantPage.Name)
		}
		if page.FM != wantPage.FM {
			t.Fatalf("page %s fm = %q, want %q", page.Name, page.FM, wantPage.FM)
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
