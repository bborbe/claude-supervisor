// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/heartbeatstate"
)

// `claude-wrapper heartbeat-state` — record what a session is doing, for the heartbeat
// timer to read. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("heartbeat-state", func(argv []string) int {
		return runHeartbeatState(argv, os.Stdin, stdinIsTerminal())
	})
}

// runHeartbeatState is `heartbeat-state (busy|idle|waiting-on-operator|clear|notification)`.
//
// The `notification` mode reads `notification_type` from the hook payload and records
// `waiting-on-operator` only for a prompt that parks the session on a person; an
// `idle_prompt` reminder records nothing.
//
// ⚠️ It returns 0 on EVERY path, including a malformed payload and an unwritable state
// directory: this runs inside the operator's turn on every prompt and stop, and a hook
// that fails the turn it observes is worse than one that writes nothing.
func runHeartbeatState(argv []string, stdin io.Reader, isTTY bool) int {
	return heartbeatstate.Run(argv, stdin, isTTY, time.Now())
}

// stdinIsTerminal reports whether stdin is a terminal, matching the Python's `isatty()`
// gate: run by hand — which is how this gets tested — stdin is the terminal and reading it
// would block forever.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
