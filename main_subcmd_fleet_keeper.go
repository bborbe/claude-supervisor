// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeeper"
)

// init registers the `claude-wrapper fleet-keeper` subcommand — one tick of the
// fleet keeper, ported from `scripts/fleet-keeper.py` with the same arguments,
// state directory, stdout and exit codes. The launchd plist can call it instead
// of the Python script. The answer-gated restart execs `claude-wrapper
// --restart-session` (CLAUDE_WRAPPER_BIN), exactly as the Python did.
func init() {
	registerSubcommand("fleet-keeper", func(argv []string) int {
		output, code := fleetkeeper.New().Run(context.Background(), argv)
		fmt.Fprint(os.Stdout, output)
		return code
	})
}

// inProcessRestarter answers the keeper's restart through the daemon's own
// one-shot restart client, in this process, instead of exec'ing the wrapper.
func inProcessRestarter(daemonURL string) fleetkeeper.Restarter {
	return func(ctx context.Context, args ...string) (fleetkeeper.ExecResult, error) {
		var session, mode, prompt, reason string
		var allowBusy, absent bool
		for index := 0; index < len(args); index++ {
			switch args[index] {
			case "--restart-session":
				index++
				session = args[index]
			case "--restart-mode":
				index++
				mode = args[index]
			case "--restart-prompt":
				index++
				prompt = args[index]
			case "--restart-reason":
				index++
				reason = args[index]
			case "--restart-allow-busy":
				allowBusy = true
			case "--restart-absent":
				absent = true
			}
		}
		var stdout, stderr bytes.Buffer
		code := runRestartCLI(ctx, daemonURL, session, mode, prompt, reason, allowBusy, absent, &stdout, &stderr)
		return fleetkeeper.ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}, nil
	}
}
