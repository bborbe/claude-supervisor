// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/keepercensus"
)

// init registers the `claude-wrapper keeper-census` subcommand — the fleet
// round's keeper census ported from `scripts/keeper-census.py`.
//
// Exit codes: 0 clean, 1 at least one row is unkept or double-kept, 2 refused.
func init() {
	registerSubcommand("keeper-census", func(argv []string) int {
		ctx, cancel := signalContext()
		defer cancel()
		return keepercensus.Run(ctx, argv, os.Stdout, os.Stderr, keepercensus.DefaultCLIDeps())
	})
}
