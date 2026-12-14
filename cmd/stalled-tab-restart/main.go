// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command stalled-tab-restart is the producer for the stalled-tab-restart port:
// it reports a stalled tab worker's refusal and hands its restart to the operator
// through one card, with the Python's arguments, stdout and exit codes, and it
// emits the row's own `action=stalled-tabs result=…` line for `probe`.
//
// The same dispatch is reachable as `claude-wrapper stalled-tab-restart …`; this
// binary exists so the port is observable from outside the daemon.
package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/stalledtabs"
)

func main() {
	os.Exit(stalledtabs.RunCLI(
		context.Background(),
		stalledtabs.DefaultDeps(),
		os.Args[1:],
		os.Stdout,
		os.Stderr,
	))
}
