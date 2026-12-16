// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/transportreadwalk"
)

// `claude-wrapper transport-read-walk [--json]` — the call-graph walk from every
// transport call site to its in-repo callers, to closure. Ported from
// `scripts/transport-read-walk.py`: same arguments, stdout, stderr and exit codes.
func init() {
	registerSubcommand("transport-read-walk", func(argv []string) int {
		return transportreadwalk.Run(argv, os.Stdout, os.Stderr)
	})
}
