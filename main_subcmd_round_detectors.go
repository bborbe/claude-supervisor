// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/rounddetectors"
)

// `claude-wrapper round-detectors` — the round's SC1 and SC2 detectors.
// Registered through the shared dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("round-detectors", func(argv []string) int {
		return rounddetectors.Run(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}
