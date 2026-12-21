// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHoldStorePathFallsBackToLegacyStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	legacy := filepath.Join(home, ".claude", "state", "session-holds.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"version":1,"holds":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := holdStorePath(); got != legacy {
		t.Fatalf("holdStorePath() = %q, want legacy %q", got, legacy)
	}
	current := filepath.Join(home, ".local", "state", "claude-supervisor", "session-holds.json")
	if err := os.MkdirAll(filepath.Dir(current), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, []byte(`{"version":1,"holds":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := holdStorePath(); got != current {
		t.Fatalf("holdStorePath() = %q, want moved %q", got, current)
	}
}
