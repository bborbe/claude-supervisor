// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// sessionOwnershipRow is one captured `session-ownership.py` call: the function,
// its input, and the Python's answer.
type sessionOwnershipRow struct {
	Name  string          `json:"name"`
	Fn    string          `json:"fn"`
	Input json.RawMessage `json:"input"`
	Got   json.RawMessage `json:"got"`
}

func TestSessionOwnershipParity(t *testing.T) {
	file, err := os.Open("testdata/session_ownership_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	rows := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var row sessionOwnershipRow
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("decode row: %v", err)
		}
		rows++
		got := normalizeJSON(t, runSessionOwnershipRow(t, row))
		want := decodeJSON(t, row.Got)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %#v, want %#v", row.Name, got, want)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if rows == 0 {
		t.Fatal("fixture held no rows")
	}
}

func normalizeJSON(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal got: %v", err)
	}
	return out
}

func decodeJSON(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return out
}

func decodeLedger(raw json.RawMessage) SpawnLedger {
	var records map[string]map[string]any
	_ = json.Unmarshal(raw, &records)
	ledger := SpawnLedger{}
	for sid, record := range records {
		ledger[sid] = SpawnLedgerRow(record)
	}
	return ledger
}

func runSessionOwnershipRow(t *testing.T, row sessionOwnershipRow) any {
	t.Helper()
	switch row.Fn {
	case "is_manager", "is_human", "is_headless":
		var in struct {
			SessionID string          `json:"session_id"`
			Ledger    json.RawMessage `json:"ledger"`
		}
		if err := json.Unmarshal(row.Input, &in); err != nil {
			t.Fatalf("%s: %v", row.Name, err)
		}
		ledger := decodeLedger(in.Ledger)
		switch row.Fn {
		case "is_manager":
			return IsManager(in.SessionID, ledger)
		case "is_human":
			return IsHuman(in.SessionID, ledger)
		default:
			return IsHeadless(in.SessionID, ledger)
		}
	case "is_headless_key":
		var in struct {
			Pane string `json:"pane"`
		}
		_ = json.Unmarshal(row.Input, &in)
		return IsHeadlessKey(in.Pane)
	case "headless_key", "owner_of":
		var in struct {
			Lines []string `json:"lines"`
			Index int      `json:"index"`
		}
		_ = json.Unmarshal(row.Input, &in)
		if row.Fn == "headless_key" {
			if got := HeadlessKey(in.Lines, in.Index); got != "" {
				return got
			}
			return nil
		}
		if got := OwnerOf(in.Lines, in.Index); got != "" {
			return got
		}
		return nil
	case "feed_rows":
		var in struct {
			Lines []string `json:"lines"`
		}
		_ = json.Unmarshal(row.Input, &in)
		pairs := [][]any{}
		for _, r := range FeedRows(in.Lines) {
			pairs = append(pairs, []any{r.Pane, r.Replayed})
		}
		return pairs
	case "live_ids":
		var in struct {
			Registry   map[string]any `json:"registry"`
			MissingDir bool           `json:"missing_dir"`
		}
		_ = json.Unmarshal(row.Input, &in)
		if in.MissingDir {
			if ids := LiveIDs(filepath.Join(t.TempDir(), "missing")); ids != nil {
				return SortedLiveIDs(ids)
			}
			return nil
		}
		dir := t.TempDir()
		for name, record := range in.Registry {
			data, _ := json.Marshal(record)
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatalf("write registry: %v", err)
			}
		}
		ids := LiveIDs(dir)
		if ids == nil {
			return nil
		}
		out := SortedLiveIDs(ids)
		sort.Strings(out)
		return out
	case "load_claims":
		var in struct {
			Payload     string `json:"payload"`
			MissingFile bool   `json:"missing_file"`
		}
		_ = json.Unmarshal(row.Input, &in)
		if in.MissingFile {
			return LoadClaims(filepath.Join(t.TempDir(), "missing.json"))
		}
		path := filepath.Join(t.TempDir(), "claims.json")
		if err := os.WriteFile(path, []byte(in.Payload), 0o600); err != nil {
			t.Fatalf("write claims: %v", err)
		}
		return LoadClaims(path)
	default:
		t.Fatalf("unknown fn %q", row.Fn)
		return nil
	}
}

func TestLoadLedgerCheckedReturnsNilOnUnreadableEndpoint(t *testing.T) {
	// An unreachable endpoint must return nil, not panic: ReadSpawnLedger's
	// failure path writes its cause to the writer, so a nil writer would crash.
	if ledger := LoadLedgerChecked("http://127.0.0.1:1"); ledger != nil {
		t.Fatalf("unreadable endpoint: ledger = %v, want nil", ledger)
	}
}
