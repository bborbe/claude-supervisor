// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestClaimStoreReadsLegacyStoreWhenMovedStoreAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("SUPERVISOR_OWNERSHIP_CLAIMS", "")
	legacy := filepath.Join(home, ".claude", "state", "ownership-claims.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"version":1,"claims":{"worker-1":{"session":"worker-1","manager":"mgr-1","note":"","claimed_at":"2026-12-01T00:00:00Z"}}}`
	if err := os.WriteFile(legacy, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewFileClaimStore("", nil)
	holder, err := store.Holder(context.Background(), "worker-1")
	if err != nil {
		t.Fatal(err)
	}
	if holder != "mgr-1" {
		t.Fatalf("holder = %q, want mgr-1", holder)
	}
}
