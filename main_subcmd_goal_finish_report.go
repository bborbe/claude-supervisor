// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/goalfinishreport"
)

// `claude-wrapper goal-finish-report` — a finished goal manager reports up the
// chain, then stands itself down. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("goal-finish-report", func(argv []string) int {
		return goalfinishreport.Run(argv, os.Stdout, os.Stderr)
	})
}
