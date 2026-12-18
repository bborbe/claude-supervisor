// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/blockedrowrouting"
)

// `claude-wrapper blocked-row-routing` — the routing record for a 🔴 BLOCKED row
// that names no owner. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("blocked-row-routing", func(argv []string) int {
		return blockedrowrouting.Run(argv, os.Stdout, os.Stderr)
	})
}
