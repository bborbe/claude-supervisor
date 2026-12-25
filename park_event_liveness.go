// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

// parkEventLivenessSnapshotMaxAge bounds how old the tick's oracle snapshot may
// be for the due-watch liveness check to answer from it. A tick's procedures run
// within seconds of the pre-step that builds the snapshot; the event-wake leg
// runs the due-park procedure between ticks and falls back to a fresh gather.
const parkEventLivenessSnapshotMaxAge = 60 * time.Second

// inProcessParkEventLiveness answers park-event's `due` liveness check in this
// process, running the same `claude-wrapper liveness-oracle --check` CLI the
// exec path spawns.
//
// Measured 2026-12-24 on the v0.589.1 300 s profile: `parkevent.probeLiveness`
// held 0.21 s (os/exec.Cmd.Run) for one spawn per due watch. `--check` asks the
// daemon's own oracle endpoint first and falls back to the in-process oracle, so
// the verdict is the one the binary produced, without the process start.
//
// Measured 2026-12-25 on the v0.599.0 300 s profile: the oracle endpoint answers
// `unknown` for 57 of 595 sessions (the heartbeat store holds no row for them),
// and `--check` then falls back to a full in-process gather (SnapshotOracleProbes:
// transcript snapshot 0.49 s, ps table 0.22 s, registry 0.16 s, holder index
// 0.11 s) — 0.83 s for one due watch. The tick's own snapshot already holds
// those inputs, so the check answers from it while it is fresh and pays the
// gather only outside a tick.
func inProcessParkEventLiveness(ctx context.Context, sessionID string) string {
	if snap := keepaliveOracleSnapshot.GetFresh(parkEventLivenessSnapshotMaxAge); snap != nil {
		switch snap.Verdict(ctx, sessionID).State {
		case pkg.LivenessLive:
			return "yes"
		case pkg.LivenessNotLive:
			return "no"
		default:
			return "unknown"
		}
	}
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
