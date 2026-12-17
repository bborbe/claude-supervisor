// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
)

// `claude-wrapper session-activity` — the Go port of
// `~/.local/bin/session-activity.py`, with the same arguments, stdout and exit
// codes.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("session-activity", func(argv []string) int {
		return sessionactivity.Main(argv, sessionactivity.DefaultConfig())
	})
}
