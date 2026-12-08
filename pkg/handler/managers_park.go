// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// ManagersPark serves the manager park: it defers ONE waiting manager's subject
// page to a wake instant and closes the manager's session.
//
// POST only, with `{"session_id": "<sid>", "wake": "<RFC3339, optional>"}`. It
// shares the fleet routes' gate — loopback-only, JSON, a bounded body, and no
// write deadline, because the close waits for the session's pid to leave and can
// outlast the server's 60 s WriteTimeout.
//
// Every outcome of a well-formed request is a 200 with a `result` token: `parked`,
// a `skip:` or a `refused:`. Only a malformed body — not JSON, no session id, a
// `wake` that is not RFC3339 — is a 400, and only a census that could not run is
// a 500.
//
// The body is whatever pkg.ManagerParker serves, written verbatim: the
// `manager_park` tool returns the same value. The contract is
// docs/manager-census.md § The park.
func ManagersPark(parker pkg.ManagerParker) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		body, ok := prepareFleetRequest(ctx, resp, req)
		if !ok {
			return
		}
		if parker == nil {
			writeError(resp, http.StatusInternalServerError,
				errors.Errorf(ctx, "manager park is not wired"))
			return
		}
		out, err := parker.Serve(ctx, body)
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
		//nolint:gosec // G705: out is JSON from the parker and this route declares application/json, never markup
		_, _ = resp.Write(out)
	})
}
