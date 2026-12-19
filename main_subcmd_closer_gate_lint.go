// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

// `claude-wrapper closer-gate-lint` — the `Stop` hook that refuses an operator
// gate on a step the global rules already authorise, plus the closer-shape
// checks. Registered through the shared dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("closer-gate-lint", func(argv []string) int {
		return closergatelint.Main(os.Stdin, os.Stderr, os.Getenv)
	})
}
