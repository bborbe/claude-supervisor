// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type a2aLivenessFixture struct {
	ParseLedgerRows []struct {
		Case string                    `json:"case"`
		Body string                    `json:"body"`
		Rows *[]map[string]interface{} `json:"rows"`
	} `json:"parse_ledger_rows"`
	StoppedState []struct {
		Case  string                 `json:"case"`
		Row   map[string]interface{} `json:"row"`
		State string                 `json:"state"`
	} `json:"stopped_state"`
	RemoteRows []struct {
		Case string                   `json:"case"`
		Rows []map[string]interface{} `json:"rows"`
		IDs  []string                 `json:"ids"`
		Out  []map[string]interface{} `json:"out"`
	} `json:"remote_rows"`
	Verdict []struct {
		Case     string                   `json:"case"`
		Rows     []map[string]interface{} `json:"rows"`
		IDs      []string                 `json:"ids"`
		Liveness map[string]interface{}   `json:"liveness"`
		Verdict  string                   `json:"verdict"`
	} `json:"verdict"`
}

func loadA2ALivenessFixture(t *testing.T) a2aLivenessFixture {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "testdata", "fleet-sweep", "a2a_liveness.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture a2aLivenessFixture
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

func TestA2ALivenessParseLedgerRows(t *testing.T) {
	for _, row := range loadA2ALivenessFixture(t).ParseLedgerRows {
		rows, ok := A2ALivenessParseLedgerRows([]byte(row.Body))
		if (row.Rows != nil) != ok {
			t.Errorf("%s: readable = %v, want %v", row.Case, ok, row.Rows != nil)
			continue
		}
		if !ok {
			continue
		}
		if len(rows) != len(*row.Rows) {
			t.Errorf("%s: %d rows, want %d", row.Case, len(rows), len(*row.Rows))
		}
	}
}

func TestA2ALivenessStoppedState(t *testing.T) {
	for _, row := range loadA2ALivenessFixture(t).StoppedState {
		if got := A2ALivenessStoppedState(row.Row); got != row.State {
			t.Errorf("%s: state = %q, want %q", row.Case, got, row.State)
		}
	}
}

func TestA2ALivenessRemoteRows(t *testing.T) {
	for _, row := range loadA2ALivenessFixture(t).RemoteRows {
		got := A2ALivenessRemoteRows(row.Rows, row.IDs)
		if len(got) != len(row.Out) {
			t.Errorf("%s: %d rows, want %d", row.Case, len(got), len(row.Out))
			continue
		}
		for index := range got {
			if got[index]["session_id"] != row.Out[index]["session_id"] {
				t.Errorf("%s: row %d session = %v, want %v",
					row.Case, index, got[index]["session_id"], row.Out[index]["session_id"])
			}
		}
	}
}

func TestA2ALivenessVerdict(t *testing.T) {
	for _, row := range loadA2ALivenessFixture(t).Verdict {
		// A nil `rows` in the fixture is the unreadable-ledger case; the capture
		// records it as JSON null, which decodes to a nil slice.
		readable := row.Rows != nil
		if got := A2ALivenessDecide(row.Rows, readable, row.IDs, row.Liveness); string(got) != row.Verdict {
			t.Errorf("%s: verdict = %q, want %q", row.Case, got, row.Verdict)
		}
	}
}
