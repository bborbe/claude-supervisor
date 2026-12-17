// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadLedgerFallsBackToLegacyAndWritesMovedStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("SUPERVISOR_INCIDENTS_LEDGER", "")
	legacy := filepath.Join(home, ".claude", "state", "incidents", "ledger.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"version":1,"incidents":[{"dedup_key":"k1"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data, refusal := ReadLedger()
	if refusal != nil {
		t.Fatalf("refusal: %s", refusal.Reason)
	}
	incidents, _ := data["incidents"].([]any)
	if len(incidents) != 1 {
		t.Fatalf("expected 1 legacy incident, got %d", len(incidents))
	}
	if err := WriteLedger(data); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(home, ".local", "state", "claude-supervisor", "incidents", "ledger.json")
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("expected moved ledger at %s: %v", moved, err)
	}
}
