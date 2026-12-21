// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetsweepbudget"
)

// `claude-wrapper fleet-sweep-budget` — the fleet sweep leg's share of the round's
// time bound, the Go port of the former `scripts/fleet-sweep-budget.py`. Registered
// through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-sweep-budget", func(argv []string) int {
		return fleetsweepbudget.Run(argv, os.Stdout, os.Stderr)
	})
}
