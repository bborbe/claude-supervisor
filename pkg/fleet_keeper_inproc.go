// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeeper"
)

// fleetKeeperRun is the seam under the check: one keeper tick, output and code.
type fleetKeeperRun func(ctx context.Context) (string, int)

// NewInProcessFleetCheck runs the fleet keeper in this process (pkg/fleetkeeper):
// the keepalive probe and the stand-down read are direct calls, not subprocesses.
// restart, when non-nil, replaces the `claude-wrapper --restart-session` exec the
// answer-gated restart would otherwise run.
//
// The keeper's own contract is unchanged: the verdict word on the first output
// line, and exit 0/1 — FleetKeeperJob.Tick validates both.
func NewInProcessFleetCheck(restart fleetkeeper.Restarter) FleetCheck {
	return newFleetCheck(func(ctx context.Context) (string, int) {
		keeper := fleetkeeper.New()
		keeper.Restart = restart
		// The Go lister is injected here because fleetkeeper cannot import pkg:
		// pkg imports fleetkeeper, so the reverse would be a cycle.
		keeper.Workers = NewEnvLiveWorkerLister()
		// Same reason as Workers, and the same failure if omitted: a nil seam makes
		// the defer-date gate answer "no page here" for every subject.
		keeper.Rows = NewVaultSubjectRowsFromEnv()
		return keeper.Run(ctx, nil)
	})
}

// newFleetCheck wraps run so a panic becomes an error, never a crash of the
// daemon, and a context done after the tick is reported as such.
func newFleetCheck(run fleetKeeperRun) FleetCheck {
	return func(ctx context.Context) (output string, code int, err error) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", 0, ctxErr //nolint:wrapcheck // callers match the context error itself
		}
		defer func() {
			if r := recover(); r != nil {
				output, code = "", 0
				err = errors.Errorf(ctx, "fleet-keeper panic: %v", r)
			}
		}()
		output, code = run(ctx)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return output, code, ctxErr //nolint:wrapcheck // callers match the context error itself
		}
		return output, code, nil
	}
}
