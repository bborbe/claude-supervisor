// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/owner"
)

// init registers the `claude-wrapper owner` subcommand — the Go CLI replacing
// `python3 scripts/owner.py`. The ownership resolution itself is the root `pkg`
// package; this subcommand is the argv/stdout/exit-code surface the two slash
// commands call.
//
// Exit codes: 0 every verdict it can answer, 2 the arguments did not resolve to
// anything readable (the Python's contract).
func init() {
	registerSubcommand("owner", func(argv []string) int {
		ctx, cancel := signalContext()
		defer cancel()
		return owner.Run(ctx, argv, os.Stdout, os.Stderr, owner.DefaultProbes())
	})
}
