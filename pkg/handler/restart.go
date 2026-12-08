// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Restart serves the one-shot restart route.
//
// POST only, with the restart_session arguments as the body. It shares the fleet
// routes' gate — loopback-only, JSON, a bounded body, no write deadline — and
// writes the restarter's reply verbatim, so the MCP tool and this route cannot
// disagree about a restart.
func Restart(restarter pkg.Restarter) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		body, ok := prepareFleetRequest(ctx, resp, req)
		if !ok {
			return
		}
		if restarter == nil {
			writeError(resp, http.StatusInternalServerError,
				errors.Errorf(ctx, "restart is not wired"))
			return
		}
		out, err := restarter.RestartSession(ctx, body)
		if err != nil {
			// A refusal is the caller's to fix and carries its token; only an
			// internal fault is a 500.
			if errors.Is(err, pkg.ErrRestartRefused) {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		//nolint:gosec // G705: out is JSON from the restarter and this route declares application/json
		_, _ = resp.Write(out)
	})
}
