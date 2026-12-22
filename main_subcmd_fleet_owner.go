// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetregister"
)

// `claude-wrapper fleet-owner` — resolve a session's fleet-tier role from its
// worker-manager registration. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-owner", func(argv []string) int {
		return runFleetOwner(argv, os.Stdout, os.Stderr)
	})
}

// runFleetOwner is `fleet-owner --session <session-id> [--session …]`.
//
// One line per session: `FLEET_OWNER <sid> <subject>` when its registration
// names the fleet branch, `NOT_FLEET_OWNER <sid> <branch>` otherwise (the branch
// is `unregistered` when no readable record exists). It answers for a session
// that has exited or has no session-ledger row, so a fleet-targeted answer can
// be confirmed legitimate from the durable registration instead of a transcript
// title.
func runFleetOwner(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("fleet-owner", flag.ContinueOnError)
	flags.SetOutput(errOut)
	var sessions []string
	flags.Func("session", "a session id to resolve (repeatable)", func(value string) error {
		sessions = append(sessions, value)
		return nil
	})
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if len(sessions) == 0 {
		_, _ = fmt.Fprintln(errOut, "usage: fleet-owner --session <session-id> [--session …]")
		return 2
	}
	for _, sessionID := range sessions {
		subject, branch, ok := fleetregister.Lookup(sessionID)
		if ok && branch == fleetregister.Branch {
			_, _ = fmt.Fprintf(out, "FLEET_OWNER %s %s\n", sessionID, subject)
			continue
		}
		shown := branch
		if !ok {
			shown = "unregistered"
		}
		_, _ = fmt.Fprintf(out, "NOT_FLEET_OWNER %s %s\n", sessionID, shown)
	}
	return 0
}
