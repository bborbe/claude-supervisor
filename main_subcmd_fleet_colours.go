// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
)

// `claude-wrapper fleet-colours` — each session's live agent colour.
//
// ⚠️ The `.py` stays until the SC2 diff and the three SC3 probes are quoted.

func init() {
	registerSubcommand("fleet-colours", func(argv []string) int {
		return fleetcolours.Main(argv, fleetColoursDeps())
	})
}

// fleetColoursDeps wires the entry point to the real machine.
func fleetColoursDeps() fleetcolours.MainDeps {
	sessionsDir := func() string {
		home, _ := os.UserHomeDir()
		return home + "/.claude/sessions"
	}
	return fleetcolours.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		SessionsExist: func() bool {
			info, err := os.Stat(sessionsDir())
			return err == nil && info.IsDir()
		},
		TTys: func() (map[int]string, bool) {
			return fleetcolours.PIDTTYsOf(context.Background(), fleetcolours.Config{})
		},
		Read: func(prefix string) fleetcolours.Census {
			// A zero Config reads the operator's own machine, which is what the
			// command does — the package's own contract.
			return fleetcolours.Read(context.Background(), fleetcolours.Config{}, prefix)
		},
	}
}
