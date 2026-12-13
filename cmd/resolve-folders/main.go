// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command resolve-folders is the producer for the resolve-folders port: it
// resolves the three vault folders a subject command reads, with the Python's
// arguments, stdout and exit codes, and it emits the row's own
// `action=resolve-folders result=…` line for `probe`.
//
// The same dispatch is reachable as `claude-wrapper resolve-folders …`; this
// binary exists so the port is observable from outside the daemon.
package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/resolvefolders"
)

func main() {
	os.Exit(resolvefolders.RunCLI(
		context.Background(),
		resolvefolders.DefaultDeps(),
		os.Args[1:],
		os.Stdout,
		os.Stderr,
	))
}
