// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

// `claude-wrapper task-decision-resolver resolve --task <path> [--root <dir>]` — whether a
// task has a wide-reach decision pending and whether it is accepted, ported from
// `scripts/task-decision-resolver.py`.
//
// Exit codes are the Python's own: 0 when the status allows the caller to proceed
// (`accepted`, `none`), 2 for every status that must block it, 64 for a usage error.
// Registered through the shared dispatcher in `main_subcommands.go`.
//
// ⚠️ The `.py` stays until its two outside callers move: `vault-cli`'s close path (a
// different repository) and `scripts/attention-ask.py`'s `resolve_task()` import (the
// sibling task). This subcommand is the close path's replacement, not its deletion.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("task-decision-resolver", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return decisionresolve.Run(ctx, argv, os.Stdout, os.Stderr)
	})
}
