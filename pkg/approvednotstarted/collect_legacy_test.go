// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package approvednotstarted

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadClaimsFallsBackToLegacyTaskClaims(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", xdg)
	t.Setenv("SUPERVISOR_TASK_CLAIMS", "")
	legacyDir := filepath.Join(home, ".claude", "state")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	claims := `{"version":1,"claims":{"vault/Claimed Task":{"vault":"vault","task":"Claimed Task"}}}`
	if err := os.WriteFile(filepath.Join(legacyDir, "task-claims.json"), []byte(claims), 0o600); err != nil {
		t.Fatal(err)
	}
	tasksDir := filepath.Join(root, "vault", "25 Tasks")
	got, ok := loadClaims(tasksDir)
	if !ok {
		t.Fatal("legacy claims not readable")
	}
	if _, found := got["Claimed Task"]; !found {
		t.Fatalf("legacy claim not returned: %#v", got)
	}
}

func TestClaimsPathUsesServiceStateDir(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", xdg)
	t.Setenv("SUPERVISOR_TASK_CLAIMS", "")
	want := filepath.Join(xdg, "claude-supervisor", "task-claims.json")
	if got := claimsPath(); got != want {
		t.Fatalf("claimsPath = %q, want %q", got, want)
	}
}
