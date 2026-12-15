// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/undertargetstate"
)

// `claude-wrapper under-target-state` — the under-target branch's state file, dedup key,
// startability snapshot, re-post verdict and suppression line. Registered through the
// shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("under-target-state", func(argv []string) int {
		return undertargetstate.Run(argv, os.Stdout, os.Stderr, "")
	})
}
