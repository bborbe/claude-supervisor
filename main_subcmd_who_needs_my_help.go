// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/whoneedsmyhelp"
)

// `claude-wrapper who-needs-my-help` — the full sweep over every live session,
// ported from the retired Python helper. Registered through the shared
// dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("who-needs-my-help", func(argv []string) int {
		return whoneedsmyhelp.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
