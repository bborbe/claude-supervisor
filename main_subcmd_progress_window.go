// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

// `claude-wrapper progress-window` — the measured progress window: did this session
// move its anchor's closure, from disk. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("progress-window", func(argv []string) int {
		return progresswindow.Run(argv, os.Stdout, os.Stderr)
	})
}
