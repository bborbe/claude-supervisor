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
	"strings"
	"testing"
)

// censusRowJSON is one row as the Python's `census()` returns it. `red` is
// JSON null for a non-red row.
type censusRowJSON struct {
	State   string   `json:"state"`
	Tier    string   `json:"tier"`
	Name    string   `json:"name"`
	SID     string   `json:"sid"`
	Keepers []string `json:"keepers"`
	Red     *string  `json:"red"`
	Why     string   `json:"why"`
}

func (r censusRowJSON) toRow() Row {
	red := ""
	if r.Red != nil {
		red = *r.Red
	}
	return Row{
		State: r.State, Tier: r.Tier, Name: r.Name, SID: r.SID,
		Keepers: r.Keepers, Red: red, Why: r.Why,
	}
}

// censusFixtureRow is one captured row from scripts/keeper-census.py's census.
type censusFixtureRow struct {
	Fn         string            `json:"fn"`
	Name       string            `json:"name"`
	PageTexts  map[string]string `json:"page_texts"`
	Live       map[string]string `json:"live"`
	States     map[string]string `json:"states"`
	Legs       map[string]bool   `json:"legs"`
	Fleet      *string           `json:"fleet"`
	Rows       []censusRowJSON   `json:"rows"`
	Mismatches []string          `json:"mismatches"`
	LiveCount  int               `json:"live_count"`
	Vault      string            `json:"vault"`
	Card       *string           `json:"card"`
	GoalCannot int               `json:"goal_cannot"`
	Tier       string            `json:"tier"`
	Want       json.RawMessage   `json:"want"`
}

// TestCensusParity replays the captured Python output for census(), render()
// and _kind_of against the Go port. The fixture was captured from the Python by
// testdata/capture_census.py before this port existed.
func TestCensusParity(t *testing.T) {
	rows := loadCensusRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runCensusRow(t, row) })
	}
	for _, name := range []string{
		"census-two-rows-plus-stale-mismatch",
		"census-fully-kept",
		"census-unrecorded-live-session",
		"census-fleet-manager-kept-by-operator",
		"census-not-live-page",
		"census-page-shares-session",
		"census-session-pages-of-kinds",
		"census-double-kept",
		"census-unkept-topicless-goal",
		"census-cannot-tell",
		"census-stale-truncation",
		"render-census-two-rows-plus-stale-mismatch",
		"render-census-fully-kept",
		"render-census-unrecorded-live-session",
		"render-card-and-goal-cannot",
		"render-not-live-truncation",
		"kind-of-fleet-mgr",
		"kind-of-topic-mgr",
		"kind-of-goal-mgr",
		"kind-of-worker",
		"kind-of-none",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func loadCensusRows(t *testing.T) []censusFixtureRow {
	t.Helper()
	file, err := os.Open("testdata/census_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []censusFixtureRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row censusFixtureRow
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

func buildCensusWorld(t *testing.T, row censusFixtureRow) *World {
	t.Helper()
	vault := t.TempDir()
	for rel, text := range row.PageTexts {
		path := filepath.Join(vault, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	scan := fixtureScan(t, vault)
	live := map[string]map[string]any{}
	for sid, name := range row.Live {
		live[sid] = map[string]any{"sessionId": sid, "name": name}
	}
	legs := row.Legs
	if legs == nil {
		legs = map[string]bool{"topic": true, "goal": true, "worker": true}
	}
	states := row.States
	if states == nil {
		states = map[string]string{}
	}
	fleet := ""
	if row.Fleet != nil {
		fleet = *row.Fleet
	}
	return &World{
		Vault:          vault,
		Live:           live,
		BySession:      scan.BySession,
		BySessionOrder: scan.BySessionOrder,
		ByName:         scan.ByName,
		GoalTopics:     scan.GoalTopics,
		Legs:           legs,
		Cadence: func(subject, branch, vault string) string {
			if state, ok := states[branch+":"+subject]; ok {
				return state
			}
			return "UNREADABLE"
		},
		Fleet: fleet,
	}
}

func runCensusRow(t *testing.T, row censusFixtureRow) {
	t.Helper()
	switch row.Fn {
	case "census":
		w := buildCensusWorld(t, row)
		var want struct {
			Rows       []censusRowJSON `json:"rows"`
			Mismatches []string        `json:"mismatches"`
		}
		censusMustUnmarshal(t, row.Want, &want)
		gotRows, gotMismatches := Census(context.Background(), w)
		if len(gotRows) != len(want.Rows) {
			t.Fatalf("rows = %d, want %d: %+v", len(gotRows), len(want.Rows), gotRows)
		}
		for i, wantRow := range want.Rows {
			got := gotRows[i]
			expected := wantRow.toRow()
			if got.State != expected.State || got.Tier != expected.Tier ||
				got.Name != expected.Name || got.SID != expected.SID ||
				got.Red != expected.Red || got.Why != expected.Why ||
				!sameStrings(got.Keepers, expected.Keepers) {
				t.Fatalf("row %d = %+v, want %+v", i, got, expected)
			}
		}
		if len(gotMismatches) != len(want.Mismatches) || (len(gotMismatches) > 0 && !reflect.DeepEqual(gotMismatches, want.Mismatches)) {
			t.Fatalf("mismatches = %q, want %q", gotMismatches, want.Mismatches)
		}
	case "render":
		var want struct {
			Text   string `json:"text"`
			Unkept int    `json:"unkept"`
			Double int    `json:"double"`
		}
		censusMustUnmarshal(t, row.Want, &want)
		rows := make([]Row, 0, len(row.Rows))
		for _, r := range row.Rows {
			rows = append(rows, r.toRow())
		}
		legs := row.Legs
		if legs == nil {
			legs = map[string]bool{"topic": true, "goal": true, "worker": true}
		}
		card := ""
		if row.Card != nil {
			card = *row.Card
		}
		text, unkept, double := Render(rows, row.Mismatches, row.LiveCount, legs, row.Vault, card, row.GoalCannot)
		if text != want.Text {
			t.Fatalf("text =\n%s\nwant:\n%s", text, want.Text)
		}
		if unkept != want.Unkept || double != want.Double {
			t.Fatalf("unkept/double = %d/%d, want %d/%d", unkept, double, want.Unkept, want.Double)
		}
	case "kind_of":
		var want string
		censusMustUnmarshal(t, row.Want, &want)
		if got := KindOf(row.Tier); got != want {
			t.Fatalf("KindOf(%q) = %q, want %q", row.Tier, got, want)
		}
	default:
		t.Fatalf("unknown fn %q", row.Fn)
	}
}

func censusMustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode want: %v", err)
	}
}
