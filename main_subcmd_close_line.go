// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/closeline"
)

// init registers the `claude-wrapper close-line` subcommand — the one producer of
// the sweep's stamped close line, ported from `scripts/close-line.py`. A command or
// agent runs it by hand; the arguments, stdout and exit codes are identical.
func init() {
	registerSubcommand("close-line", func(argv []string) int {
		return closeline.Run(argv, os.Stdout, os.Stderr)
	})
}
