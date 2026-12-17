// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

// `claude-wrapper escalation-manager` — the manager that owns one task, for a blocked
// `ESCALATION` row. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("escalation-manager", func(argv []string) int {
		return escalationmanager.Run(argv, os.Stdout, os.Stderr)
	})
}
