// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/stalledtabs"
)

// `claude-wrapper stalled-tab-restart` — the stalled tab worker's report-and-hand-
// over leg. Registered through the shared dispatcher in `main_subcommands.go`.
//
// It replaces the Python script this port deletes, keeping its arguments, stdout
// and exit codes, and adding `probe` — the producer that emits this row's own
// `action=stalled-tabs result=…` line.
func init() {
	registerSubcommand("stalled-tab-restart", func(argv []string) int {
		return runStalledTabRestart(argv, os.Stdout, os.Stderr)
	})
}

// runStalledTabRestart dispatches one invocation.
func runStalledTabRestart(argv []string, out, errOut io.Writer) int {
	return stalledtabs.RunCLI(
		context.Background(), stalledtabs.DefaultDeps(), argv, out, errOut,
	)
}
