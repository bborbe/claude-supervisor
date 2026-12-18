// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/stuckheal"
)

// init registers the `claude-wrapper stuck-heal` subcommand — the stuck-headless
// worker decision ported from `scripts/stuck-heal.py`. It prints the action for a
// manager to execute and never performs the heal itself.
func init() {
	registerSubcommand("stuck-heal", func(argv []string) int {
		return stuckheal.Run(argv, os.Stdout, os.Stderr, stuckheal.Deps{})
	})
}
