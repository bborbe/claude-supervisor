// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/transportreadwalk"
)

// `claude-wrapper transport-read-walk [--json]` — the call-graph walk from every
// transport call site to its in-repo callers, to closure.
// Ported from `scripts/transport-read-walk.py`: same arguments, stdout, stderr and exit codes.
func init() {
	registerSubcommand("transport-read-walk", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return transportreadwalk.Run(ctx, argv, os.Stdout, os.Stderr)
	})
}
