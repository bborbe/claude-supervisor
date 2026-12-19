// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/transportreadcheck"
)

// `claude-wrapper transport-read-check [tree] [--capture]` — the three-state
// consistency check for every enumerated transport read.
// Ported from `scripts/transport-read-check.py`: same arguments, stdout and exit codes.
func init() {
	registerSubcommand("transport-read-check", func(argv []string) int {
		return transportreadcheck.Main(os.Stdout, argv)
	})
}
