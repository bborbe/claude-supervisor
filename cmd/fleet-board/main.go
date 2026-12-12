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
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func main() {
	var (
		stuckMin     = flag.Int("stuck-min", 20, "minutes past which a running session counts as stuck")
		jsonOut      = flag.Bool("json", false, "emit the document, not just the box JSON")
		mismatches   = flag.Bool("mismatches", false, "report sessions whose registry name no longer names their task")
		managerCount = flag.Bool("manager-count", false, "print only the live manager count and exit")
	)
	flag.Parse()

	opts := fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: *stuckMin}
	switch {
	case *managerCount:
		opts.Mode = fleetboard.ModeManagerCount
	case *mismatches:
		opts.Mode = fleetboard.ModeMismatches
	case *jsonOut:
		opts.Mode = fleetboard.ModeJSON
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// Run prints its own diagnostics: every refusal names itself on stderr before
	// returning, so the caller must not add a second line.
	if err := fleetboard.Run(ctx, opts, fleetboard.DefaultSources(ctx, *stuckMin), os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
}
