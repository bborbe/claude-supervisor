// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/takeoverleg"
)

// `claude-wrapper takeover-leg` — the takeover gate: may THIS tier act on a row?
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("takeover-leg", func(argv []string) int {
		return takeoverleg.Run(argv, os.Stdout, os.Stderr)
	})
}
