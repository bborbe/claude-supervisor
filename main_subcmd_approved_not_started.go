// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/approvednotstarted"
)

// `claude-wrapper approved-not-started` — approved-but-unstarted tasks, the
// count, the oldest age and the rows over one tick; the Go home of
// `scripts/approved-not-started.py`.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("approved-not-started", func(argv []string) int {
		return approvednotstarted.Main(argv, approvedNotStartedDeps())
	})
}

// approvedNotStartedDeps wires the entry point to the real machine.
func approvedNotStartedDeps() approvednotstarted.Deps {
	deps := approvednotstarted.DefaultDeps()
	deps.Context = context.Background()
	return deps
}
