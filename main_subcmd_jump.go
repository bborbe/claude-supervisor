// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/jump"
)

// `claude-wrapper jump` — a port of `scripts/jump.py`, with the same
// arguments, stdout and exit codes.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("jump", func(argv []string) int {
		return runJump(argv, os.Stdout, os.Stderr)
	})
}

// runJump is the Python's `main()`.
func runJump(argv []string, out, errOut io.Writer) int {
	return jump.Main(argv, out, errOut, jump.DefaultDeps())
}
