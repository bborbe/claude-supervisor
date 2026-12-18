// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/orphancandidates"
)

// `claude-wrapper orphan-candidates` — open work whose owning session is gone.
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("orphan-candidates", func(argv []string) int {
		return orphancandidates.Run(argv, os.Stdout, os.Stderr)
	})
}
