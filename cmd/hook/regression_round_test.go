// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRegressionSweepRound(t *testing.T) {
	root := t.TempDir()
	vault := filepath.Join(root, "vault")
	defer wireHookFixture(vault)()
	if err := os.MkdirAll(filepath.Join(vault, "23 Topics"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "23 Topics", "T.md"),
		[]byte("## Goals\n- [[G]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "25 Tasks", "A.md"),
		[]byte("---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\nNo metric.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "out", "reading.json")
	receipt := filepath.Join(root, "receipt.json")
	if err := os.WriteFile(receipt, []byte(`{"round_started_at": 1765968000}`), 0o644); err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(root, "history")
	if code := runRegressionSweepRound([]string{"T", vault, out, receipt, history, "G"}); code != 0 {
		t.Fatalf("success round exited %d, want 0", code)
	}
	reading, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("out not written: %v", err)
	}
	if !strings.Contains(string(reading), `"topic": "T"`) {
		t.Fatalf("out missing topic: %s", reading)
	}
	if _, err := os.Stat(filepath.Join(history, "0001.json")); err != nil {
		t.Fatalf("history snapshot not written: %v", err)
	}

	// A sweep failure short-circuits before the repair filer: exit 2, error JSON.
	out2 := filepath.Join(root, "out", "reading2.json")
	if code := runRegressionSweepRound([]string{"NoTopic", vault, out2, receipt, history, "G"}); code != 2 {
		t.Fatalf("unknown topic exited %d, want 2", code)
	}
	errReading, err := os.ReadFile(out2)
	if err != nil || !strings.Contains(string(errReading), `"error":`) {
		t.Fatalf("error JSON not written: %v %s", err, errReading)
	}

	// A receipt without round_started_at refuses with 4 before the sweep.
	badReceipt := filepath.Join(root, "bad-receipt.json")
	if err := os.WriteFile(badReceipt, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runRegressionSweepRound([]string{"T", vault, out2, badReceipt, history, "G"}); code != 4 {
		t.Fatalf("bad receipt exited %d, want 4", code)
	}

	// Too few arguments is usage exit 2.
	if code := runRegressionSweepRound([]string{"T"}); code != 2 {
		t.Fatalf("short args exited %d, want 2", code)
	}
}
