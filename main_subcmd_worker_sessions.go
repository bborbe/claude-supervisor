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

// `claude-wrapper worker-sessions` — count live worker sessions, the fleet-wide
// worker target's unit. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("worker-sessions", func(argv []string) int {
		return runWorkerSessions(argv, os.Stdout, os.Stderr)
	})
}

// runWorkerSessions is `worker-sessions [--list | --count | --populations]
// [--endpoint URL]`.
func runWorkerSessions(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("worker-sessions", flag.ContinueOnError)
	flags.SetOutput(errOut)
	list := flags.Bool("list", false, "print every live worker session")
	count := flags.Bool("count", false, "print only the number of live worker sessions")
	populations := flags.Bool("populations", false,
		"print the manager / interactive / headless populations and their total")
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	// Accepted and ignored — see pkg.WorkerSessionsConfig. Callers still pass
	// them, so removing them breaks those callers.
	ledgerDir := flags.String("ledger-dir", "",
		"ACCEPTED AND IGNORED — the ledger comes from the endpoint")
	dir := flags.String("dir", "",
		"ACCEPTED AND IGNORED — the registry left the liveness path")
	heartbeatDir := flags.String("heartbeat-dir", "",
		"ACCEPTED AND IGNORED — the endpoint computes freshness")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunWorkerSessions(pkg.WorkerSessionsConfig{
		List:         *list,
		Count:        *count,
		Populations:  *populations,
		Endpoint:     spawnLedgerEndpoint(*endpoint),
		LedgerDir:    *ledgerDir,
		Dir:          *dir,
		HeartbeatDir: *heartbeatDir,
	}, out, errOut)
}
