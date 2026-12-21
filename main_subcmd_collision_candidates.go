// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/collisioncandidates"
)

// `claude-wrapper collision-candidates` — session pairs whose task bodies name
// the same artifact. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("collision-candidates", func(argv []string) int {
		return collisioncandidates.Run(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}
