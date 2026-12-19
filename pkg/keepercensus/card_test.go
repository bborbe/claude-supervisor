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
	"strings"
	"testing"
)

type cardCall struct {
	DedupKey string   `json:"dedup_key"`
	Payload  string   `json:"payload"`
	Options  []string `json:"options"`
	Context  string   `json:"context"`
}

// cardFixtureRow is one captured row from scripts/keeper-census.py's card and
// episode helpers.
type cardFixtureRow struct {
	Fn                string          `json:"fn"`
	Name              string          `json:"name"`
	Episodes          *string         `json:"episodes"`
	Record            map[string]any  `json:"record"`
	Blocked           bool            `json:"blocked"`
	NotifyReturnsNone bool            `json:"notify_returns_none"`
	Rows              []censusRowJSON `json:"rows"`
	Seed              map[string]any  `json:"seed"`
	Now               float64         `json:"now"`
	Want              json.RawMessage `json:"want"`
}

// TestCardParity replays the captured Python output for the card and episode
// helpers against the Go port. The fixture was captured from the Python by
// testdata/capture_card.py before this port existed.
func TestCardParity(t *testing.T) {
	rows := loadCardRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runCardRow(t, row) })
	}
	for _, name := range []string{
		"load-episodes-missing",
		"load-episodes-valid",
		"load-episodes-invalid-json",
		"load-episodes-non-object",
		"save-episodes-record",
		"save-episodes-empty-deletes",
		"save-episodes-unwritable",
		"card-payload-no-red",
		"card-payload-one-red",
		"card-payload-many-red",
		"raise-card-green",
		"raise-card-first-red",
		"raise-card-same-day",
		"raise-card-next-day",
		"raise-card-save-fails",
		"raise-card-empty-item",
		"raise-card-empty-item-same-day",
		"raise-card-day-absent-seed",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func loadCardRows(t *testing.T) []cardFixtureRow {
	t.Helper()
	file, err := os.Open("testdata/card_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []cardFixtureRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row cardFixtureRow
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

func runCardRow(t *testing.T, row cardFixtureRow) {
	t.Helper()
	switch row.Fn {
	case "load_episodes":
		dir := t.TempDir()
		path := filepath.Join(dir, "episodes.json")
		if row.Episodes != nil {
			if err := os.WriteFile(path, []byte(*row.Episodes), 0o600); err != nil {
				t.Fatalf("write episodes: %v", err)
			}
		}
		var want map[string]any
		cardMustUnmarshal(t, row.Want, &want)
		got := LoadEpisodes(path)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("LoadEpisodes = %v, want %v", got, want)
		}
	case "save_episodes":
		dir := t.TempDir()
		path := filepath.Join(dir, "episodes.json")
		if row.Blocked {
			blocker := filepath.Join(dir, "blocker")
			if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
				t.Fatalf("write blocker: %v", err)
			}
			path = filepath.Join(blocker, "episodes.json")
		}
		var want struct {
			OK     bool           `json:"ok"`
			File   map[string]any `json:"file"`
			Exists *bool          `json:"exists"`
		}
		cardMustUnmarshal(t, row.Want, &want)
		got := SaveEpisodes(path, row.Record)
		if got != want.OK {
			t.Fatalf("SaveEpisodes = %v, want %v", got, want.OK)
		}
		if want.File != nil {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read saved episodes: %v", err)
			}
			var saved map[string]any
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatalf("decode saved episodes: %v", err)
			}
			if !reflect.DeepEqual(saved, want.File) {
				t.Fatalf("saved episodes = %v, want %v", saved, want.File)
			}
		}
		if want.Exists != nil {
			_, err := os.Stat(path)
			exists := err == nil
			if exists != *want.Exists {
				t.Fatalf("file exists = %v, want %v", exists, *want.Exists)
			}
		}
	case "card_payload":
		var want string
		cardMustUnmarshal(t, row.Want, &want)
		got := CardPayload(cardRows(row.Rows))
		if got != want {
			t.Fatalf("CardPayload =\n%s\nwant:\n%s", got, want)
		}
	case "raise_card":
		dir := t.TempDir()
		path := filepath.Join(dir, "episodes.json")
		if row.Blocked {
			blocker := filepath.Join(dir, "blocker")
			if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
				t.Fatalf("write blocker: %v", err)
			}
			path = filepath.Join(blocker, "episodes.json")
		} else if row.Seed != nil {
			payload, err := json.Marshal(row.Seed)
			if err != nil {
				t.Fatalf("encode seed: %v", err)
			}
			if err := os.WriteFile(path, payload, 0o600); err != nil {
				t.Fatalf("write seed: %v", err)
			}
		}
		var want struct {
			Item     *string        `json:"item"`
			Calls    []cardCall     `json:"calls"`
			Episodes map[string]any `json:"episodes"`
		}
		cardMustUnmarshal(t, row.Want, &want)
		var calls []cardCall
		notify := func(dedupKey, payload string, options []string, context string) string {
			calls = append(calls, cardCall{
				DedupKey: dedupKey, Payload: payload, Options: options, Context: context,
			})
			if row.NotifyReturnsNone {
				return ""
			}
			return "item-" + string(rune('0'+len(calls)))
		}
		got := RaiseCard(cardRows(row.Rows), row.Now, path, notify)
		// The temp dir is machine-specific: normalise it the way the capture did.
		for i := range calls {
			calls[i].Payload = strings.ReplaceAll(calls[i].Payload, dir, "<TMP>")
			calls[i].Context = strings.ReplaceAll(calls[i].Context, dir, "<TMP>")
			calls[i].DedupKey = strings.ReplaceAll(calls[i].DedupKey, dir, "<TMP>")
		}
		wantItem := ""
		if want.Item != nil {
			wantItem = *want.Item
		}
		if got != wantItem {
			t.Fatalf("RaiseCard = %q, want %q", got, wantItem)
		}
		if len(calls) != len(want.Calls) || (len(calls) > 0 && !reflect.DeepEqual(calls, want.Calls)) {
			t.Fatalf("notify calls = %+v, want %+v", calls, want.Calls)
		}
		var episodes map[string]any
		if raw, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(raw, &episodes); err != nil {
				t.Fatalf("decode episodes: %v", err)
			}
		}
		if !reflect.DeepEqual(episodes, want.Episodes) {
			t.Fatalf("episodes = %v, want %v", episodes, want.Episodes)
		}
	default:
		t.Fatalf("unknown fn %q", row.Fn)
	}
}

func cardRows(rows []censusRowJSON) []Row {
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toRow())
	}
	return out
}

func cardMustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode want: %v", err)
	}
}
