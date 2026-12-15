// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

// `claude-wrapper goal-closure-read` — read one subject page's closure evidence.
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("goal-closure-read", func(argv []string) int {
		return goalclosureread.Run(argv, os.Stdout, os.Stderr)
	})
}
