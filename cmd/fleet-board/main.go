// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command fleet-board renders the fleet status board.
//
// It is the Go home of `scripts/fleet-board.py`. The flags mirror the Python
// script's, so a caller re-pointed at this binary needs no argument change.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	opts, err := fleetboard.ParseArgs(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "fleet-board: %v\n%s\n", err, fleetboard.Usage())
		os.Exit(2)
	}

	// Run prints its own diagnostics: every refusal names itself on stderr before
	// returning, so the caller must not add a second line.
	if err := fleetboard.Run(ctx, opts, fleetboard.DefaultSources(ctx, opts.StuckMin), os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
}
