// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"github.com/bborbe/errors"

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
			flag := args[index]
			var target *string
			switch flag {
			case "--restart-session":
				target = &session
			case "--restart-mode":
				target = &mode
			case "--restart-prompt":
				target = &prompt
			case "--restart-reason":
				target = &reason
			case "--restart-allow-busy":
				allowBusy = true
			case "--restart-absent":
				absent = true
			}
			if target == nil {
				continue
			}
			if index+1 >= len(args) {
				return fleetkeeper.ExecResult{}, errors.Errorf(ctx, "restart flag %s expects a value", flag)
			}
			index++
			*target = args[index]
		}
		var stdout, stderr bytes.Buffer
		code := runRestartCLI(ctx, daemonURL, session, mode, prompt, reason, allowBusy, absent, &stdout, &stderr)
		result := fleetkeeper.ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}
		if ctxErr := ctx.Err(); ctxErr != nil {
			// A deadline or cancel mid-call is not the restart's answer: surface it so
			// the keeper's timed-out and could-not-run branches are reachable.
			return result, ctxErr //nolint:wrapcheck // the keeper matches the context error itself
		}
		return result, nil
	}
}
