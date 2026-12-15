// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper session-exit-coverage` — the headless exit-record coverage
// reading. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("session-exit-coverage", func(argv []string) int {
		return runSessionExitCoverage(argv, os.Stdout, os.Stderr)
	})
}

// runSessionExitCoverage is
// `session-exit-coverage [--window-hours 24] [--now ISO] [--endpoint URL] [--dir D]`.
//
// It prints one job line and exits 0; an unreadable spawn ledger exits 2, the
// same refusal `spawn-ledger` makes, because an unreadable population must never
// read as 100% coverage.
func runSessionExitCoverage(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("session-exit-coverage", flag.ContinueOnError)
	flags.SetOutput(errOut)
	windowHours := flags.Float64("window-hours", 24, "how far back to measure")
	nowText := flags.String("now", "", "ISO-8601 instant to treat as now")
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	dir := flags.String("dir", "", "override the exit-record store path")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	now := time.Now()
	if *nowText != "" {
		parsed, err := time.Parse(time.RFC3339, *nowText)
		if err != nil {
			fmt.Fprintf(errOut, "session-exit-coverage: --now is not an ISO-8601 instant: %v\n", err)
			return 2
		}
		now = parsed
	}
	if *windowHours <= 0 {
		fmt.Fprintln(errOut, "session-exit-coverage: --window-hours must be positive")
		return 2
	}
	ledger := pkg.ReadSpawnLedger(
		spawnLedgerEndpoint(*endpoint), pkg.SpawnLedgerDefaultTimeout, errOut, nil)
	if ledger == nil {
		fmt.Fprintln(errOut, "session-exit-coverage: spawn ledger unreadable")
		return 2
	}
	coverage := pkg.ComputeSessionExitCoverage(
		ledger, *dir, now, time.Duration(*windowHours*float64(time.Hour)))
	fmt.Fprintln(out, coverage.Line())
	return 0
}
