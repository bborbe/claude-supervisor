// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigFromEnvUsesMovedStateDirs(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", xdg)
	cfg := ConfigFromEnv(func(string) (string, bool) { return "", false })
	if cfg.StateDir != filepath.Join(xdg, "claude-supervisor", "manager-receipts") {
		t.Fatalf("StateDir = %q", cfg.StateDir)
	}
	if cfg.HandbackDir != filepath.Join(xdg, "claude-supervisor", "fleet-handback") {
		t.Fatalf("HandbackDir = %q", cfg.HandbackDir)
	}
	if cfg.LivenessStateDir != filepath.Join(xdg, "claude-supervisor", "sweep-gate") {
		t.Fatalf("LivenessStateDir = %q", cfg.LivenessStateDir)
	}
	if cfg.PredispatchDir != filepath.Join(xdg, "claude-supervisor", "manager-predispatch") {
		t.Fatalf("PredispatchDir = %q", cfg.PredispatchDir)
	}
	if cfg.LegacyStateDir != filepath.Join(home, ".claude", "state", "manager-receipts") {
		t.Fatalf("LegacyStateDir = %q", cfg.LegacyStateDir)
	}
}

func TestReadReceiptFallsBackToLegacyStore(t *testing.T) {
	root := t.TempDir()
	moved := filepath.Join(root, "moved")
	legacy := filepath.Join(root, "legacy")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "goal--demo.json"),
		[]byte(`{"marker": "legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Runner{cfg: Config{StateDir: moved, LegacyStateDir: legacy}}
	got := r.readReceipt("goal--demo")
	if got["marker"] != "legacy" {
		t.Fatalf("legacy receipt not read: %#v", got)
	}
}

func TestExplicitEnvDisablesLegacyFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "xdg"))
	cfg := ConfigFromEnv(func(name string) (string, bool) {
		if name == "MANAGER_RECEIPT_STATE_DIR" {
			return "/tmp/explicit", true
		}
		return "", false
	})
	if cfg.StateDir != "/tmp/explicit" || cfg.LegacyStateDir != "" {
		t.Fatalf("explicit override must disable legacy fallback: %#v", cfg)
	}
}
