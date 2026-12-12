// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package observablereprobe

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

// goldenRow is one captured case. `want` is decoded per `fn` because it is an
// array for `observables` and a string for `field`.
type goldenRow struct {
	Case        string                `json:"case"`
	Fn          string                `json:"fn"`
	Text        string                `json:"text"`
	Repo        string                `json:"repo"`
	Key         string                `json:"key"`
	Want        json.RawMessage       `json:"want"`
	WantError   bool                  `json:"want_error"`
	WantErr     string                `json:"want_err"`
	Obs         obsJSON               `json:"obs"`
	Probe       map[string]probeEntry `json:"probe"`
	Observables []obsJSON             `json:"observables"`
	Data        map[string]any        `json:"data"`
	WantVerdict string                `json:"want_verdict"`
	WantReason  string                `json:"want_reason"`
	Ends        string                `json:"ends"`
}

type obsJSON struct {
	Kind   string `json:"kind"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

type probeEntry struct {
	Data   map[string]any `json:"data"`
	Error  string         `json:"error"`
	Stderr string         `json:"stderr"`
}

// probeFrom replays the captured probe outcomes. A missing entry is an error so a
// row that silently probes the wrong target fails loudly.
func probeFrom(spec map[string]probeEntry) ProbeFunc {
	return func(repo string, number int) (map[string]any, error) {
		key := repo + "#" + itoa(number)
		entry, ok := spec[key]
		if !ok {
			return nil, &probeErr{"no fixture entry for " + key}
		}
		if entry.Error != "" {
			if entry.Stderr != "" {
				return nil, &probeErr{entry.Error + ": " + entry.Stderr}
			}
			return nil, &probeErr{entry.Error}
		}
		return entry.Data, nil
	}
}

type probeErr struct{ msg string }

func (e *probeErr) Error() string { return e.msg }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func readGolden(t *testing.T) []goldenRow {
	t.Helper()
	f, err := os.Open("testdata/observable_reprobe_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	var rows []goldenRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var row goldenRow
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("decode row: %v", err)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	return rows
}

func obsList(in []obsJSON) []Observable {
	out := make([]Observable, 0, len(in))
	for _, o := range in {
		out = append(out, Observable{Kind: o.Kind, Repo: o.Repo, Number: o.Number})
	}
	return out
}

func assertObservables(t *testing.T, want []obsJSON, got []Observable) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d (got %#v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || got[i].Repo != want[i].Repo || got[i].Number != want[i].Number {
			t.Fatalf("[%d] = %#v, want %#v", i, got[i], want[i])
		}
	}
}

// TestObservableReprobeParity replays every captured row. Each row was produced by
// running the Python before any deletion, so a mismatch is a real divergence.
func TestObservableReprobeParity(t *testing.T) {
	rows := readGolden(t)
	if len(rows) == 0 {
		t.Fatal("fixture is empty")
	}
	seenFn := map[string]bool{}
	for _, row := range rows {
		row := row
		t.Run(row.Case, func(t *testing.T) {
			seenFn[row.Fn] = true
			switch row.Fn {
			case "observables":
				var want []obsJSON
				if err := json.Unmarshal(row.Want, &want); err != nil {
					t.Fatalf("decode want: %v", err)
				}
				assertObservables(t, want, Observables(row.Text, row.Repo))
			case "field":
				got, err := field(row.Data, row.Key)
				if row.WantError {
					if err == nil {
						t.Fatalf("field(%v, %q) = %q, want error", row.Data, row.Key, got)
					}
					if err.Error() != row.WantErr {
						t.Fatalf("err = %q, want %q", err.Error(), row.WantErr)
					}
					return
				}
				var want string
				if err := json.Unmarshal(row.Want, &want); err != nil {
					t.Fatalf("decode want: %v", err)
				}
				if err != nil {
					t.Fatalf("field(%v, %q) error = %v", row.Data, row.Key, err)
				}
				if got != want {
					t.Fatalf("field(%v, %q) = %q, want %q", row.Data, row.Key, got, want)
				}
			case "one":
				obs := Observable{Kind: row.Obs.Kind, Repo: row.Obs.Repo, Number: row.Obs.Number}
				v, reason := one(obs, probeFrom(row.Probe), row.Repo)
				if v != row.WantVerdict || reason != row.WantReason {
					t.Fatalf("one() = (%q, %q), want (%q, %q)", v, reason, row.WantVerdict, row.WantReason)
				}
			case "verdict":
				v, reason := Verdict(obsList(row.Observables), probeFrom(row.Probe), row.Repo)
				if v != row.WantVerdict || reason != row.WantReason {
					t.Fatalf("Verdict() = (%q, %q), want (%q, %q)", v, reason, row.WantVerdict, row.WantReason)
				}
			case "run":
				v, reason, err := Run(row.Ends, row.Repo)
				if row.WantError {
					if err == nil {
						t.Fatalf("Run(%q, %q) = (%q, %q), want error", row.Ends, row.Repo, v, reason)
					}
					return
				}
				if err != nil {
					t.Fatalf("Run(%q, %q) error = %v", row.Ends, row.Repo, err)
				}
				if v != row.WantVerdict || reason != row.WantReason {
					t.Fatalf("Run() = (%q, %q), want (%q, %q)", v, reason, row.WantVerdict, row.WantReason)
				}
			default:
				t.Fatalf("unknown fn %q", row.Fn)
			}
		})
	}
	for _, fn := range []string{"observables", "field", "one", "verdict", "run"} {
		if !seenFn[fn] {
			t.Fatalf("no fixture row exercises %q", fn)
		}
	}
}
