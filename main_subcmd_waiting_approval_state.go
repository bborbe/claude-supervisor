// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/waitingapproval"
)

// `claude-wrapper waiting-approval-state <verb> …` — the waiting-approval card's dedup
// key and its state file, ported from `scripts/waiting-approval-state.py`.
//
// The verbs are `key`, `verify`, `write`, `read` and `clear`; the exit codes are the
// Python's own (0 ok, 2 refused, 3 no state recorded). Registered through the shared
// dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("waiting-approval-state", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		cfg := waitingapproval.Config{StateDir: waitingapproval.DefaultStateDir()}
		return waitingapproval.Run(ctx, cfg, argv, os.Stdout, os.Stderr)
	})
}
