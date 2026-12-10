// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// `claude-wrapper session-holds` — the operator's durable "do not work on this"
// mark. Registered through the shared dispatcher in `main_subcommands.go`.
//
// It replaces the Python script this port deletes, keeping the four verbs'
// arguments, stdout and exit codes, and adding `probe` — the producer that emits
// this row's own `action=session-holds result=…` line.
func init() {
	registerSubcommand("session-holds", func(argv []string) int {
		return runSessionHolds(argv, os.Stdout, os.Stderr)
	})
}

// runSessionHolds dispatches one invocation.
func runSessionHolds(argv []string, out, errOut io.Writer) int {
	return sessionholds.RunCLI(
		context.Background(), sessionholds.DefaultDeps(), argv, out, errOut,
	)
}
