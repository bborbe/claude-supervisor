// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetregister"
)

// `claude-wrapper fleet-register` — write the Fleet Manager's `worker-manager`
// registration. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-register", func(argv []string) int {
		return runFleetRegister(argv, os.Stdout, os.Stderr)
	})
}

// runFleetRegister is `fleet-register [--session-id <id>] [--vault <vault>]`.
//
// ⚠️ A refusal still prints a line the caller can parse: `REFUSED\t<why>`. The
// Python's contract is that a caller reading the first field never sees a silent
// success, and a traceback would be exactly that.
func runFleetRegister(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("fleet-register", flag.ContinueOnError)
	flags.SetOutput(errOut)
	sessionID := flags.String("session-id", os.Getenv("CLAUDE_CODE_SESSION_ID"),
		"defaults to $CLAUDE_CODE_SESSION_ID")
	vault := flags.String("vault", "",
		"the vault this session runs in; defaults to the cwd's basename")
	if err := flags.Parse(argv); err != nil {
		return 1
	}

	name := *sessionID
	if !fleetregister.BareSessionID(name) {
		fmt.Fprintf(out, "REFUSED\tno usable session id (%s) — cannot name the registration file\n",
			pkg.PyRepr(name))
		return 1
	}
	subject := *vault
	if subject == "" {
		if cwd, err := os.Getwd(); err == nil {
			subject = filepath.Base(cwd)
		}
	}

	path, err := fleetregister.Write(name, subject, time.Now())
	if err != nil {
		fmt.Fprintf(out, "REFUSED\tcannot write the registration: %s\n", err.Error())
		return 1
	}
	fmt.Fprintf(out, "registered %s (%s) -> %s\n", fleetregister.Subject, fleetregister.Branch, path)
	return 0
}
