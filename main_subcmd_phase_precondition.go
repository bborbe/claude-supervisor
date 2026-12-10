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

// `claude-wrapper phase-precondition` — the phase precondition's verdict for one
// subject page. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("phase-precondition", func(argv []string) int {
		return runPhasePrecondition(argv, os.Stdout, os.Stderr)
	})
}

// runPhasePrecondition is `phase-precondition --page <path> --branch goal|topic`.
func runPhasePrecondition(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("phase-precondition", flag.ContinueOnError)
	flags.SetOutput(errOut)
	page := flags.String("page", "", "the subject page")
	branch := flags.String("branch", "", "goal or topic")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *page == "" || *branch == "" {
		io.WriteString(errOut, "usage: phase-precondition --page <path> --branch goal|topic\n")
		return 2
	}
	return pkg.RunPhasePrecondition(*page, *branch, out, errOut)
}
