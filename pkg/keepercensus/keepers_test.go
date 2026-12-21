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
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// keepersRow is one captured row from scripts/keeper-census.py's keeper logic.
type keepersRow struct {
	Fn        string            `json:"fn"`
	Name      string            `json:"name"`
	PageTexts map[string]string `json:"page_texts"`
	Live      []string          `json:"live"`
	States    map[string]string `json:"states"`
	Legs      map[string]bool   `json:"legs"`
	Fleet     *string           `json:"fleet"`
	Page      []string          `json:"page"`
	Keepers   []string          `json:"keepers"`
	Pages     [][]string        `json:"pages"`
	Want      json.RawMessage   `json:"want"`
}

// TestKeepersParity replays the captured Python output for the keeper logic
// against the Go port. The fixture was captured from the Python by
// testdata/capture_keepers.py before this port existed.
func TestKeepersParity(t *testing.T) {
	rows := loadKeepersRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runKeepersRow(t, row) })
	}
	for _, name := range []string{
		"topic-kept",
		"topic-no-leg",
		"topicless-goal-kept",
		"topicless-goal-no-leg",
		"topicless-goal-outside-population",
		"goal-under-armed-topic",
		"flagged-goal-under-unkept-topic",
		"unflagged-goal-under-unkept-topic",
		"agent-flagged-goal-not-kept-by-tick",
		"cannot-tell-topic-hands-nothing-to-tick",
		"live-topic-stopped-loop-keeps-goal-unkept",
		"flagged-goal-outside-eligible-population",
		"live-stopped-goal-manager-leaves-worker-unkept",
		"worker-kept-by-goal-manager",
		"worker-fleet-round-no-goal",
		"unreadable-loop-probe-cannot-tell",
		"double-kept-worker-two-goal-managers",
		"owner-no-page",
		"owner-live-armed",
		"owner-live-unarmed",
		"owner-absent",
		"red-unkept",
		"red-double-kept",
		"red-single",
		"page-for-none",
		"page-for-precedence",
		"goal-rung-cannot-none",
		"goal-rung-cannot-one",
		"tick-keeps-operator-flag",
		"tick-not-kept-agent-flag",
		"prefetch-warms-owner-cache",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func loadKeepersRows(t *testing.T) []keepersRow {
	t.Helper()
	file, err := os.Open("testdata/keepers_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []keepersRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row keepersRow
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

func buildKeepersWorld(t *testing.T, row keepersRow) *World {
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
	for _, sid := range row.Live {
		live[sid] = map[string]any{"sessionId": sid, "name": sid}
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
		Vault:      vault,
		Live:       live,
		BySession:  scan.BySession,
		ByName:     scan.ByName,
		GoalTopics: scan.GoalTopics,
		Legs:       legs,
		Cadence: func(subject, branch, vault string) string {
			if state, ok := states[branch+":"+subject]; ok {
				return state
			}
			return "UNREADABLE"
		},
		Fleet: fleet,
		Now:   time.Now,
	}
}

func runKeepersRow(t *testing.T, row keepersRow) {
	t.Helper()
	switch row.Fn {
	case "keepers_of":
		w := buildKeepersWorld(t, row)
		var want struct {
			Keepers []string `json:"keepers"`
			Why     string   `json:"why"`
			Cannot  bool     `json:"cannot"`
		}
		keepersMustUnmarshal(t, row.Want, &want)
		page := w.ByName[PageKey{Kind: row.Page[0], Name: row.Page[1]}]
		if page == nil {
			t.Fatalf("no page %v in scanned world", row.Page)
		}
		keepers, why, cannot := KeepersOf(context.Background(), page, w)
		if !reflect.DeepEqual(keepers, want.Keepers) {
			t.Fatalf("keepers = %v, want %v", keepers, want.Keepers)
		}
		if why != want.Why {
			t.Fatalf("why = %q, want %q", why, want.Why)
		}
		if cannot != want.Cannot {
			t.Fatalf("cannot = %v, want %v", cannot, want.Cannot)
		}
	case "owner":
		w := buildKeepersWorld(t, row)
		var want struct {
			Live    *bool  `json:"live"`
			Cadence string `json:"cadence"`
			Owns    bool   `json:"owns"`
			Cannot  bool   `json:"cannot"`
			Why     string `json:"why"`
		}
		keepersMustUnmarshal(t, row.Want, &want)
		got := w.Owner(row.Page[0], row.Page[1])
		wantLive := false
		if want.Live != nil {
			wantLive = *want.Live
		}
		if got.Live != wantLive {
			t.Fatalf("live = %v, want %v", got.Live, wantLive)
		}
		if got.Cadence != want.Cadence {
			t.Fatalf("cadence = %q, want %q", got.Cadence, want.Cadence)
		}
		if got.Owns != want.Owns || got.Cannot != want.Cannot {
			t.Fatalf("owns/cannot = %v/%v, want %v/%v", got.Owns, got.Cannot, want.Owns, want.Cannot)
		}
		if got.Why != want.Why {
			t.Fatalf("why = %q, want %q", got.Why, want.Why)
		}
	case "red":
		var want *string
		keepersMustUnmarshal(t, row.Want, &want)
		expected := ""
		if want != nil {
			expected = *want
		}
		if got := Red(row.Keepers); got != expected {
			t.Fatalf("Red(%v) = %q, want %q", row.Keepers, got, expected)
		}
	case "page_for":
		var want *string
		keepersMustUnmarshal(t, row.Want, &want)
		bySession := map[string][]*Page{}
		for _, pair := range row.Pages {
			bySession["sid"] = append(bySession["sid"], &Page{Kind: pair[0], Name: pair[1]})
		}
		got := PageFor("sid", bySession)
		expected := ""
		if want != nil {
			expected = *want
		}
		actual := ""
		if got != nil {
			actual = got.Kind + ":" + got.Name
		}
		if actual != expected {
			t.Fatalf("PageFor = %q, want %q", actual, expected)
		}
	case "goal_rung_cannot":
		w := buildKeepersWorld(t, row)
		var want int
		keepersMustUnmarshal(t, row.Want, &want)
		if got := GoalRungCannot(w); got != want {
			t.Fatalf("GoalRungCannot = %d, want %d", got, want)
		}
	case "flagged_tick_keeps":
		w := buildKeepersWorld(t, row)
		var want bool
		keepersMustUnmarshal(t, row.Want, &want)
		page := w.ByName[PageKey{Kind: row.Page[0], Name: row.Page[1]}]
		if page == nil {
			t.Fatalf("no page %v in scanned world", row.Page)
		}
		if got := FlaggedTickKeeps(context.Background(), page, w); got != want {
			t.Fatalf("FlaggedTickKeeps = %v, want %v", got, want)
		}
	case "prefetch_owners":
		w := buildKeepersWorld(t, row)
		var want map[string]struct {
			Live    *bool  `json:"live"`
			Cadence string `json:"cadence"`
			Owns    bool   `json:"owns"`
			Cannot  bool   `json:"cannot"`
			Why     string `json:"why"`
		}
		keepersMustUnmarshal(t, row.Want, &want)
		PrefetchOwners(w)
		if len(w.owners) != len(want) {
			t.Fatalf("owner cache has %d entries, want %d", len(w.owners), len(want))
		}
		for key, expected := range want {
			parts := strings.SplitN(key, ":", 2)
			got := w.Owner(parts[0], parts[1])
			if got.Cadence != expected.Cadence || got.Owns != expected.Owns || got.Cannot != expected.Cannot || got.Why != expected.Why {
				t.Fatalf("owner %s = %+v, want %+v", key, got, expected)
			}
			wantLive := false
			if expected.Live != nil {
				wantLive = *expected.Live
			}
			if got.Live != wantLive {
				t.Fatalf("owner %s live = %v, want %v", key, got.Live, wantLive)
			}
		}
	default:
		t.Fatalf("unknown fn %q", row.Fn)
	}
}

func keepersMustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode want: %v", err)
	}
}

// TestFlaggedRowIneligibleDeferDate covers the defer-date branch of the
// row-keyed eligibility gate: a future date is deferred, a past date is due, an
// unreadable value is ineligible, and a row with no defer date is eligible.
// Task rows serve defer_date_raw; goal rows serve only defer_date.
func TestFlaggedRowIneligibleDeferDate(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	base := pkg.VaultAPIRow{Flag: true, Status: "in_progress"}

	deferred := base
	deferred.DeferDateRaw = "2026-12-22"
	if !flaggedRowIneligible(ctx, deferred, now) {
		t.Fatal("a future defer_date must be ineligible")
	}

	due := base
	due.DeferDateRaw = "2026-12-20"
	if flaggedRowIneligible(ctx, due, now) {
		t.Fatal("a past defer_date must be eligible")
	}

	invalid := base
	invalid.DeferDateRaw = "not-a-date"
	if !flaggedRowIneligible(ctx, invalid, now) {
		t.Fatal("an unreadable defer_date must be ineligible")
	}

	if flaggedRowIneligible(ctx, base, now) {
		t.Fatal("a flagged in-progress row with no defer_date must be eligible")
	}

	// Goal rows serve defer_date only (vault-api serves defer_date_raw on
	// TaskItem), so the defer must still be read from defer_date.
	goalDeferred := base
	goalDeferred.DeferDate = "2026-12-22"
	if !flaggedRowIneligible(ctx, goalDeferred, now) {
		t.Fatal("a goal row deferred by defer_date must be ineligible")
	}

	goalDue := base
	goalDue.DeferDate = "2026-12-20"
	if flaggedRowIneligible(ctx, goalDue, now) {
		t.Fatal("a goal row due by defer_date must be eligible")
	}

	goalGoTime := base
	goalGoTime.DeferDate = "2026-12-22 00:00:00 +0000 UTC"
	if !flaggedRowIneligible(ctx, goalGoTime, now) {
		t.Fatal("a goal defer_date in Go time.String() form must be ineligible")
	}

	goalInvalid := base
	goalInvalid.DeferDate = "not-a-date"
	if !flaggedRowIneligible(ctx, goalInvalid, now) {
		t.Fatal("an unreadable goal defer_date must be ineligible")
	}

	rawWins := base
	rawWins.DeferDateRaw = "2026-12-20"
	rawWins.DeferDate = "2026-12-22"
	if flaggedRowIneligible(ctx, rawWins, now) {
		t.Fatal("defer_date_raw must take precedence over defer_date")
	}

	invalidFlag := base
	invalidFlag.DeferDateInvalid = true
	if !flaggedRowIneligible(ctx, invalidFlag, now) {
		t.Fatal("a row flagged defer_date_invalid must be ineligible")
	}
}
