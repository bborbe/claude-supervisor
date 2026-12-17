// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

// `claude-wrapper jump-link` — a port of `scripts/jump-link.py`, with the same
// arguments, stdout and exit codes.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("jump-link", func(argv []string) int {
		return runJumpLink(argv, os.Stdout, os.Stderr)
	})
}

// runJumpLink is the Python's `main(argv[1:])`.
func runJumpLink(argv []string, out, errOut io.Writer) int {
	return jumplink.Main(argv, out, errOut, jumplink.DefaultDeps())
}
