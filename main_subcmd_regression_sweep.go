// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

// `claude-wrapper regression-sweep` — the Go port of
// `scripts/regression-sweep.py`, with the same arguments, stdout and exit
// codes. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("regression-sweep", func(argv []string) int {
		return regressionsweep.Main(argv, regressionsweep.DefaultConfig())
	})
}
