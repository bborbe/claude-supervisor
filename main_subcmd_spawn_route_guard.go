// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper spawn-route-guard` — the PreToolUse Bash guard that refuses a hand-run
// `wezterm cli spawn` putting a `role: agent` row in a tab, or anything in the role map's
// Hold window. Registered through the shared dispatcher in `main_subcommands.go`.
//
// The payload arrives on stdin and the verdict leaves as the exit code (0 allow, 2 deny),
// which is the contract `hooks/hooks.json` registers it under. Arguments are ignored: the
// Python took none, and a hook entry that grows one must not silently change the verdict.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("spawn-route-guard", func(_ []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return pkg.RunSpawnRouteGuard(ctx, spawnRouteGuardConfig(), os.Stdin, os.Stderr)
	})
}

// spawnRouteGuardConfig binds the guard's environment, the way the Python read it: the
// two environment variables plus the three paths under the operator's home directory.
//
// This is the only place the process reads its own environment — `pkg` takes every value
// as a field, so a test points the guard at a fixture tree instead of the real vault.
func spawnRouteGuardConfig() pkg.SpawnRouteGuardConfig {
	home, _ := os.UserHomeDir()
	return pkg.SpawnRouteGuardConfig{
		KillSwitch:  os.Getenv("SUPERVISOR_SPAWN_ROUTE_GUARD"),
		SessionID:   os.Getenv("CLAUDE_CODE_SESSION_ID"),
		StateDir:    filepath.Join(home, ".claude", "state", "spawn-route-guard"),
		RoleMapPath: filepath.Join(home, ".cache", "wezterm-role-map.json"),
		VaultRoot:   filepath.Join(home, "Documents", "Obsidian"),
	}
}
