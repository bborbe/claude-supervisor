// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// `claude-wrapper manager-predispatch` — the pre-dispatch gate helper (all CLI
// modes plus the Go-only `--api` mode for the Python client added in the deletion slice). Registered through
// the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("manager-predispatch", func(argv []string) int {
		return managerpredispatch.Run(context.Background(), argv, os.Stdin, os.Stdout, os.Stderr)
	})
}
