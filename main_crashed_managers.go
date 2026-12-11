// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// crashedManagersMode turns the binary into the one-shot crashed-managers scan.
// It is a flag mode rather than a separate binary so command steps name the
// installed binary bare, the way they named `python3` before the port.
var (
	crashedManagersMode = flag.String("crashed-managers-mode", "",
		"run the crashed-managers scan and exit: json (diagnosis) or post (one card per uncovered subject)")
	crashedManagersVault = flag.String("crashed-managers-vault",
		"~/Documents/Obsidian/private-personal",
		"vault root the crashed-managers scan reads")
	crashedManagersStateDir = flag.String("crashed-managers-state-dir", "",
		"sweep-gate state dir; defaults to MANAGER_LIVENESS_STATE_DIR or ~/.claude/state/sweep-gate")
)

// maybeRunCrashedManagers runs the scan and exits when its mode flag is set. It is
// a one-shot: it never builds the supervisor and binds no listener.
func maybeRunCrashedManagers(ctx context.Context) {
	mode := *crashedManagersMode
	if mode == "" {
		return
	}
	if mode != "json" && mode != "post" {
		fmt.Fprintf(os.Stderr, "unknown -crashed-managers-mode %q (want json or post)\n", mode)
		os.Exit(2)
	}
	stateDir := *crashedManagersStateDir
	if stateDir == "" {
		stateDir = os.Getenv("MANAGER_LIVENESS_STATE_DIR")
	}
	if stateDir == "" {
		stateDir = "~/.local/state/claude-supervisor/sweep-gate"
	}
	os.Exit(pkg.RunCrashedManagers(ctx, pkg.CrashedManagersConfig{
		Vault:    *crashedManagersVault,
		StateDir: stateDir,
		Post:     mode == "post",
	}, os.Stdout, os.Stderr))
}
