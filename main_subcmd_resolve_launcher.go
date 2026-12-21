// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/resolvelauncher"
)

// `claude-wrapper resolve-launcher` — the launcher, source, role and chip a
// RESUME must use; the Go home of `scripts/resolve-launcher.py`.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("resolve-launcher", func(argv []string) int {
		return resolvelauncher.Main(argv, resolveLauncherDeps())
	})
}

// resolveLauncherDeps wires the entry point to the real machine.
func resolveLauncherDeps() resolvelauncher.Deps {
	deps := resolvelauncher.DefaultDeps()
	deps.Context = context.Background()
	return deps
}

// resumeLauncher answers a restarted session's launcher from the rule the
// subcommand prints, in-process.
func resumeLauncher(ctx context.Context, sessionID, cwd, role string) (string, string, error) {
	deps := resolvelauncher.DefaultDeps()
	deps.Context = ctx
	return resolvelauncher.Resolve(ctx, sessionID, cwd, role == pkg.RoleManager, deps)
}
