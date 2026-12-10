// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper check-spawn-ledger` — the mode-decision gate over the spawn ledger.
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("check-spawn-ledger", func(argv []string) int {
		return runCheckSpawnLedger(argv, os.Stdout, os.Stderr)
	})
}

// runCheckSpawnLedger is `check-spawn-ledger [--endpoint URL] [--since-hours 24] [--now ISO]`.
func runCheckSpawnLedger(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("check-spawn-ledger", flag.ContinueOnError)
	flags.SetOutput(errOut)
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	sinceHours := flags.Float64("since-hours", pkg.CheckSpawnLedgerDefaultWindowHours,
		"how far back to judge")
	now := flags.String("now", "", "ISO-8601 instant to treat as now")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunCheckSpawnLedger(pkg.CheckSpawnLedgerConfig{
		Endpoint:   spawnLedgerEndpoint(*endpoint),
		SinceHours: *sinceHours,
		Now:        *now,
	}, out, errOut)
}
