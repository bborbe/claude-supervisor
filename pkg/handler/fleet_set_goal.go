// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// FleetSetGoalSurface is the fleet-wide goal arming both the REST route and the
// fleet goal MCP tool serve, so the two surfaces cannot drift.
type FleetSetGoalSurface interface {
	FleetSetGoalReport(
		ctx context.Context,
		request pkg.FleetGoalRequest,
	) (pkg.FleetGoalReport, error)
}

// FleetSetGoal serves the fleet goal REST route: the REST half of the fleet
// goal MCP tool. Same gate and same write-deadline handling as the
// sibling fleet routes, because a serial run has the same shape.
//
// A malformed request — both shapes, or neither — is refused here with 400 before
// any session is touched, rather than reported once per session.
func FleetSetGoal(surface FleetSetGoalSurface) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		raw, ok := prepareFleetRequest(ctx, resp, req)
		if !ok {
			return
		}
		var request pkg.FleetGoalRequest
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &request); err != nil {
				writeError(resp, http.StatusBadRequest,
					errors.Wrapf(ctx, err, "decode body failed"))
				return
			}
		}
		report, err := surface.FleetSetGoalReport(ctx, request)
		if err != nil {
			if errors.Is(err, pkg.ErrFleetGoalShape) {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(resp).Encode(report)
	})
}
