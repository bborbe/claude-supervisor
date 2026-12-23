// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/fleetscreen"
)

// `claude-wrapper fleet-screen` — write the fleet round's one-screen chat print
// (`<round>.screen`) from `<round>.render`, the manager's open-items ledger and the
// attention board, or append the tail's verdict lines to both files.
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-screen", func(argv []string) int {
		return fleetscreen.Run(argv, os.Stdout, os.Stderr, func() string {
			return libtime.NewCurrentDateTime().Now().String()
		})
	})
}
