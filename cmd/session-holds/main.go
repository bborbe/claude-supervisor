// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command session-holds is the producer for the session-holds port: it runs the
// four verbs the `hold` skill documents (`is-held`, `hold`, `release`, `list`) with
// the Python's arguments, stdout and exit codes, and it emits the row's own
// `action=session-holds result=…` line for `probe`.
//
// The same dispatch is reachable as `claude-wrapper session-holds …`; this binary
// exists so the port is observable from outside the daemon.
package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

func main() {
	os.Exit(sessionholds.RunCLI(
		context.Background(),
		sessionholds.DefaultDeps(),
		os.Args[1:],
		os.Stdout,
		os.Stderr,
	))
}
