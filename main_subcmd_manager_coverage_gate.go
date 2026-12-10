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

// `claude-wrapper manager-coverage-gate` — the dispatch gate for the manager round's
// coverage step. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("manager-coverage-gate", func(argv []string) int {
		return runManagerCoverageGate(argv, os.Stdout, os.Stderr)
	})
}

// runManagerCoverageGate is
// `manager-coverage-gate --tracked <file> --delta <verdict> [--changed <names>] [--subject <path>]`.
func runManagerCoverageGate(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("manager-coverage-gate", flag.ContinueOnError)
	flags.SetOutput(errOut)
	tracked := flags.String("tracked", "", "one owner path per line")
	delta := flags.String("delta", "", "the sweep's own delta as rendered")
	changed := flags.String("changed", "", "names that moved, comma- or newline-separated")
	subject := flags.String("subject", "", "the subject page, emitted on any change")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunManagerCoverageGate(pkg.ManagerCoverageGateConfig{
		Tracked: *tracked,
		Delta:   *delta,
		Changed: *changed,
		Subject: *subject,
	}, out, errOut)
}
