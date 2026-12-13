// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/closerdailyreading"
)

// `claude-wrapper closer-daily-reading` — one day's SC4 reading over the
// closer-gate-lint records. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("closer-daily-reading", func(argv []string) int {
		return closerdailyreading.Run(argv, os.Stdout, os.Stderr, os.Getenv)
	})
}
