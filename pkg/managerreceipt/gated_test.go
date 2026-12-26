// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gatedTestEnv points every manager-receipt directory at a fresh temp root.
func gatedTestEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for key, value := range map[string]string{
		"MANAGER_RECEIPT_STATE_DIR":     filepath.Join(root, "state"),
		"MANAGER_HANDBACK_STATE_DIR":    filepath.Join(root, "handback"),
		"MANAGER_LIVENESS_STATE_DIR":    filepath.Join(root, "liveness"),
		"MANAGER_PREDISPATCH_STATE_DIR": filepath.Join(root, "predispatch"),
		"MANAGER_RECEIPT_PROJECTS_ROOT": filepath.Join(root, "projects"),
		"SUPERVISOR_SESSIONS_DIR":       filepath.Join(root, "sessions"),
		"CLAUDE_WRAPPER_BIN":            filepath.Join(root, "no-such-wrapper"),
		"CLAUDE_CODE_SESSION_ID":        "",
	} {
		t.Setenv(key, value)
	}
	return root
}

func runReceipt(t *testing.T, argv ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), argv, &out, &errOut)
	return code, out.String()
}

func TestGatedListsOnlyThisRoundsGatedSteps(t *testing.T) {
	gatedTestEnv(t)
	if code, out := runReceipt(t, "--start", "--topic", "Topic One", "--tier", "topic"); code != 0 {
		t.Fatalf("start: exit %d: %s", code, out)
	}
	if code, out := runReceipt(t, "--gated", "--topic", "Topic One"); code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("gated before any gate: exit %d out %q", code, out)
	}
	if code, out := runReceipt(t, "--gate", "--topic", "Topic One", "--step", "readings"); code != 0 {
		t.Fatalf("gate readings: exit %d: %s", code, out)
	}
	if code, out := runReceipt(t, "--gate", "--topic", "Topic One", "--tier", "topic", "--step", "sweep"); code != 0 {
		t.Fatalf("gate sweep: exit %d: %s", code, out)
	}
	code, out := runReceipt(t, "--gated", "--topic", "Topic One")
	if code != 0 {
		t.Fatalf("gated: exit %d: %s", code, out)
	}
	if got := strings.Fields(out); len(got) != 2 || got[0] != "readings" || got[1] != "sweep" {
		t.Fatalf("gated steps = %q, want readings and sweep", out)
	}
}

func TestGatedIsEmptyWithoutAReceipt(t *testing.T) {
	gatedTestEnv(t)
	code, out := runReceipt(t, "--gated", "--topic", "Topic One")
	if code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("gated without receipt: exit %d out %q", code, out)
	}
}

func TestGatedIgnoresAnEarlierRoundsGateEntry(t *testing.T) {
	root := gatedTestEnv(t)
	if code, out := runReceipt(t, "--start", "--topic", "Topic One", "--tier", "topic"); code != 0 {
		t.Fatalf("start: exit %d: %s", code, out)
	}
	// An entry written before round_started_at belongs to an earlier round and must
	// not be listed.
	stateDir := filepath.Join(root, "state")
	if err := os.WriteFile(filepath.Join(stateDir, "topic-one.gated"),
		[]byte("1000000000.000 readings\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := runReceipt(t, "--gated", "--topic", "Topic One")
	if code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("gated with an earlier entry: exit %d out %q", code, out)
	}
}
