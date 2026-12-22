// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/whoneedsme"
)

// `claude-wrapper who-needs-me` — the port of the retired script's argument path
// (the `--jump <PANE>` form). Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("who-needs-me", func(argv []string) int {
		return whoneedsme.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
