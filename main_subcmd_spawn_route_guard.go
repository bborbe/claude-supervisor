// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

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
		return pkg.RunSpawnRouteGuard(pkg.SpawnRouteGuardDefaultConfig(), os.Stdin, os.Stderr)
	})
}
