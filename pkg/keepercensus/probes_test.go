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

	"github.com/bborbe/claude-supervisor/pkg"
)

// probesRow is one captured row from scripts/keeper-census.py's probes.
type probesRow struct {
	Fn       string          `json:"fn"`
	Name     string          `json:"name"`
	File     *string         `json:"file"`
	Env      string          `json:"env"`
	Which    *string         `json:"which"`
	Stdout   string          `json:"stdout"`
	RC       int             `json:"rc"`
	Error    bool            `json:"error"`
	DedupKey string          `json:"dedup_key"`
	Payload  string          `json:"payload"`
	Options  []string        `json:"options"`
	Context  string          `json:"context"`
	Argv     []string        `json:"argv"`
	Subject  string          `json:"subject"`
	Branch   string          `json:"branch"`
	Vault    string          `json:"vault"`
	Want     json.RawMessage `json:"want"`
}

// TestProbesParity replays the captured Python output for the probes against
// the Go port. The fixture was captured from the Python by
// testdata/capture_probes.py before this port existed.
func TestProbesParity(t *testing.T) {
	rows := loadProbesRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runProbesRow(t, row) })
	}
	for _, name := range []string{
		"legs-topic-only",
		"legs-goal-only",
		"legs-empty-file",
		"legs-no-files",
		"ask-bin-env-override",
		"ask-bin-on-path",
		"ask-bin-fallback",
		"read-live-list",
		"read-live-invalid-json",
		"read-live-json-null",
		"read-live-nonzero-exit",
		"fleet-session-id",
		"fleet-session-nonzero",
		"notify-item-id",
		"notify-no-item-line",
		"cadence-ok",
		"cadence-unknown-word",
		"cadence-empty-subject",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func loadProbesRows(t *testing.T) []probesRow {
	t.Helper()
	file, err := os.Open("testdata/probes_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []probesRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row probesRow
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

func runProbesRow(t *testing.T, row probesRow) {
	t.Helper()
	switch row.Fn {
	case "legs":
		var want map[string]bool
		probesMustUnmarshal(t, row.Want, &want)
		var got map[string]bool
		if row.File == nil {
			got = LegsFromPaths(nil)
		} else {
			path := filepath.Join(t.TempDir(), "legs.md")
			if err := os.WriteFile(path, []byte(*row.File), 0o600); err != nil {
				t.Fatalf("write leg file: %v", err)
			}
			got = Legs(path)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Legs = %v, want %v", got, want)
		}
	case "attention_ask_bin":
		var want string
		probesMustUnmarshal(t, row.Want, &want)
		foundPath := filepath.Join(t.TempDir(), "attention-ask")
		getenv := func(key string) string {
			if key == "ATTENTION_ASK_BIN" {
				return row.Env
			}
			return ""
		}
		lookPath := func(name string) (string, bool) {
			if row.Which != nil {
				return foundPath, true
			}
			return "", false
		}
		got := AttentionAskBin(getenv, lookPath)
		switch {
		case want == "<FOUND>":
			want = foundPath
		case strings.HasPrefix(want, "<HOME>"):
			home, _ := os.UserHomeDir()
			want = filepath.Join(home, ".local", "bin", "attention-ask")
		}
		if got != want {
			t.Fatalf("AttentionAskBin = %q, want %q", got, want)
		}
	case "read_live":
		deps := Deps{Run: func(argv []string) (string, bool) {
			if row.Error {
				return "", false
			}
			return row.Stdout, row.RC == 0
		}}
		got, ok := ReadLive(deps)
		if string(row.Want) == "null" {
			if ok {
				t.Fatalf("ReadLive = (%v, true), want (nil, false)", got)
			}
			return
		}
		var want map[string]map[string]any
		probesMustUnmarshal(t, row.Want, &want)
		if !ok {
			t.Fatalf("ReadLive ok = false, want true")
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ReadLive = %v, want %v", got, want)
		}
	case "fleet_session":
		deps := Deps{Run: func(argv []string) (string, bool) {
			if row.Error {
				return "", false
			}
			return row.Stdout, row.RC == 0
		}}
		got := FleetSession(deps)
		if string(row.Want) == "null" {
			if got != "" {
				t.Fatalf("FleetSession = %q, want \"\"", got)
			}
			return
		}
		var want string
		probesMustUnmarshal(t, row.Want, &want)
		if got != want {
			t.Fatalf("FleetSession = %q, want %q", got, want)
		}
	case "notify":
		var want string
		if string(row.Want) != "null" {
			probesMustUnmarshal(t, row.Want, &want)
		}
		var captured []string
		deps := Deps{Run: func(argv []string) (string, bool) {
			captured = argv
			if row.Error {
				return "", false
			}
			return row.Stdout, true
		}}
		attentionAsk := "/opt/attention-ask"
		if len(row.Argv) > 0 && row.Argv[0] != "<ASK_BIN>" {
			attentionAsk = row.Argv[0]
		}
		wantArgv := append([]string(nil), row.Argv...)
		if len(wantArgv) > 0 && wantArgv[0] == "<ASK_BIN>" {
			wantArgv[0] = attentionAsk
		}
		got := Notify(deps, attentionAsk, row.DedupKey, row.Payload, row.Options, row.Context)
		if !reflect.DeepEqual(captured, wantArgv) {
			t.Fatalf("argv = %v, want %v", captured, wantArgv)
		}
		if got != want {
			t.Fatalf("Notify = %q, want %q", got, want)
		}
	case "cadence":
		var want string
		probesMustUnmarshal(t, row.Want, &want)
		deps := Deps{LoopState: fakeLoopState(row.Stdout, row.RC)}
		got := Cadence(context.Background(), deps, row.Subject, row.Branch, row.Vault)
		if got != want {
			t.Fatalf("Cadence = %q, want %q", got, want)
		}
	default:
		t.Fatalf("unknown fn %q", row.Fn)
	}
}

// fakeLoopState mirrors pkg.NewLoopStateProbe's parse of a `manager-liveness
// --state` answer: an unrecognised word or a non-zero exit is UNREADABLE, never
// INVALID.
func fakeLoopState(stdout string, rc int) func(context.Context, string, string, string) (string, string, error) {
	return func(context.Context, string, string, string) (string, string, error) {
		if rc != 0 {
			return pkg.LoopStateUnreadable, "", nil
		}
		first := strings.SplitN(stdout, "\n", 2)[0]
		fields := strings.Split(first, "\t")
		state := strings.TrimSpace(fields[0])
		detail := ""
		if len(fields) > 2 {
			detail = strings.TrimSpace(fields[2])
		}
		if !pkg.LoopStateKnown(state) {
			return pkg.LoopStateUnreadable, detail, nil
		}
		return state, detail, nil
	}
}

func probesMustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode want: %v", err)
	}
}
