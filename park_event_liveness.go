// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

// inProcessParkEventLiveness answers park-event's `due` liveness check in this
// process, running the same `claude-wrapper liveness-oracle --check` CLI the
// exec path spawns.
//
// Measured 2026-12-24 on the v0.589.1 300 s profile: `parkevent.probeLiveness`
// held 0.21 s (os/exec.Cmd.Run) for one spawn per due watch. `--check` asks the
// daemon's own oracle endpoint first and falls back to the in-process oracle, so
// the verdict is the one the binary produced, without the process start.
func inProcessParkEventLiveness(ctx context.Context, sessionID string) string {
	probeCtx, cancel := context.WithTimeout(ctx, parkevent.LivenessTimeout)
	defer cancel()
	var stdout, stderr strings.Builder
	switch livenessoracle.Run(probeCtx, []string{"--check", sessionID}, &stdout, &stderr) {
	case livenessoracle.ExitLive:
		return "yes"
	case livenessoracle.ExitAbsent:
		return "no"
	default:
		return "unknown"
	}
}
