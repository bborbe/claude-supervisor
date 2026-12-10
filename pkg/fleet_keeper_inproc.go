// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeeper"
)

// NewInProcessFleetCheck runs the fleet keeper in this process (pkg/fleetkeeper):
// the keepalive probe and the stand-down read are direct calls, not subprocesses.
// restart, when non-nil, replaces the `claude-wrapper --restart-session` exec the
// answer-gated restart would otherwise run.
//
// The keeper's own contract is unchanged: the verdict word on the first output
// line, and exit 0/1 — FleetKeeperJob.Tick validates both.
func NewInProcessFleetCheck(restart fleetkeeper.Restarter) FleetCheck {
	return func(ctx context.Context) (string, int, error) {
		keeper := fleetkeeper.New()
		keeper.Restart = restart
		output, code := keeper.Run(ctx, nil)
		return output, code, nil
	}
}
