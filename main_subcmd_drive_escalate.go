// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/driveescalate"
)

// `claude-wrapper drive-escalate` — card a wait that has not moved for 24 h
// (`scripts/drive-escalate.py`). Registered through the shared dispatcher in
// `main_subcommands.go`.

func init() {
	registerSubcommand("drive-escalate", func(argv []string) int {
		return driveescalate.Run(argv, os.Stdout, os.Stderr, driveescalate.Deps{})
	})
}
