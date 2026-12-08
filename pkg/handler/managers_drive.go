// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// ManagersDrive serves the unblock drive: it types the daemon's configured line
// into ONE waiting manager's pane, once per state.
//
// POST only, with `{"session_id": "<sid>"}`. It shares the fleet routes' gate —
// loopback-only, JSON, a bounded body, and no write deadline, because a ready-
// gated send can outlast the server's 60 s WriteTimeout.
//
// Every outcome of a well-formed request is a 200 with a `result` token:
// `delivered`, a `skip:` or a `refused:`. A skip or a refusal is an answer, not a
// failure, so a caller that drives a list reads one shape for all of them. Only a
// malformed body is a 400, and only a census that could not run is a 500.
//
// The body is whatever pkg.ManagerDriver serves, written verbatim: the
// `manager_drive` tool returns the same value. The contract is
// docs/manager-census.md § The unblock drive.
func ManagersDrive(driver pkg.ManagerDriver) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		body, ok := prepareFleetRequest(ctx, resp, req)
		if !ok {
			return
		}
		if driver == nil {
			writeError(resp, http.StatusInternalServerError,
				errors.Errorf(ctx, "manager drive is not wired"))
			return
		}
		out, err := driver.Serve(ctx, body)
		if err != nil {
			if errors.Is(err, pkg.ErrInvalidManagerRequest) {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		//nolint:gosec // G705: out is JSON from the driver and this route declares application/json, never markup
		_, _ = resp.Write(out)
	})
}
