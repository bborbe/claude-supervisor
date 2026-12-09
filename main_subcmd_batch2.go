// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The second batch of command-invoked helpers: the spawn-ledger reader and the
// own-park check that composes it. Registered through the same dispatcher as the
// first batch — see `main_subcommands.go`.

// init registers this batch with the subcommand dispatcher.
func init() {
	registerSubcommand("spawn-ledger", func(argv []string) int {
		return runSpawnLedger(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("own-park-check", func(argv []string) int {
		return runOwnParkCheck(argv, os.Stdout, os.Stderr)
	})
}

// spawnLedgerEndpoint resolves the store base: the argument, then
// `$ATTENTION_STORE_URL`, then the default. The env read lives here, not in pkg.
func spawnLedgerEndpoint(override string) string {
	if override != "" {
		return override
	}
	return os.Getenv("ATTENTION_STORE_URL")
}

// runSpawnLedger is `spawn-ledger --json`: the ledger as one JSON object, exit 2
// when it cannot be read.
func runSpawnLedger(argv []string, out, errOut io.Writer) int {
	if len(argv) != 1 || argv[0] != "--json" {
		fmt.Fprintln(errOut, "usage: spawn-ledger --json")
		return 2
	}
	rows := pkg.ReadSpawnLedger(spawnLedgerEndpoint(""), pkg.SpawnLedgerDefaultTimeout, errOut, nil)
	if rows == nil {
		fmt.Fprintln(errOut, "spawn-ledger: unreadable")
		return 2
	}
	body, err := pkg.PyJSONDumps(rows)
	if err != nil {
		fmt.Fprintf(errOut, "spawn-ledger: %v\n", err)
		return 2
	}
	fmt.Fprintln(out, string(body))
	return 0
}

// runOwnParkCheck is `own-park-check --self … --session … [--session …]`.
func runOwnParkCheck(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("own-park-check", flag.ContinueOnError)
	flags.SetOutput(errOut)
	self := flags.String("self", "", "the asking session's id")
	sessions := &stringList{}
	flags.Var(sessions, "session", "a worker session id; repeatable")
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	if err := flags.Parse(argv); err != nil {
		return 2
	}

	var ledger pkg.SpawnLedger
	if *self != "" {
		ledger = pkg.ReadSpawnLedger(
			spawnLedgerEndpoint(*endpoint), pkg.SpawnLedgerDefaultTimeout, errOut, nil)
	}
	for _, sessionID := range sessions.values {
		own, reason := pkg.OwnParkVerdict(*self, sessionID, ledger)
		fmt.Fprintln(out, pkg.FormatOwnParkVerdict(own, sessionID, reason))
	}
	if *self != "" && ledger != nil {
		return 0
	}
	return 2
}

// stringList is a repeatable string flag.
type stringList struct {
	values []string
}

// String renders the collected values for the flag package's usage output.
func (l *stringList) String() string {
	return fmt.Sprintf("%v", l.values)
}

// Set appends one occurrence of the flag.
func (l *stringList) Set(value string) error {
	l.values = append(l.values, value)
	return nil
}
