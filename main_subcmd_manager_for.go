// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/managerfor"
)

// `claude-wrapper manager-for` — which live manager owns a goal; the Go home of
// `scripts/manager-for.py`.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("manager-for", func(argv []string) int {
		return managerfor.Main(argv, managerForDeps())
	})
}

// managerForDeps wires the entry point to the real machine.
func managerForDeps() managerfor.Deps {
	deps := managerfor.DefaultDeps()
	deps.Context = context.Background()
	return deps
}
