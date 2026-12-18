// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/subjectreap"
)

// `claude-wrapper subject-reap` — reap a manager whose subject is terminal.
// Registered through the shared dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("subject-reap", func(argv []string) int {
		return subjectreap.Run(argv, os.Stdout, os.Stderr)
	})
}
