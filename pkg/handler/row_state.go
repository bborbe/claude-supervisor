// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// RowStateReader answers the actual session state for one row.
type RowStateReader interface {
	Serve(ctx context.Context, request pkg.RowStateRequest) (pkg.RowStateResult, error)
}

// RowState serves GET /api/1.0/row-state?vault=<vault>&kind=<task|goal|topic>&name=<page title>:
// the actual session state claude-wrapper reports for one row.
//
// GET only, loopback only. The answer is the five-value RowSessionState
// vocabulary (no session, starting, live, closing, unknown) plus the session's
// real mode as session_type and its pane for a live session. A malformed
// request (missing vault or name, unknown kind) is a 400; a measurement failure
// is a 200 carrying `state: unknown` with a detail, never a state the wrapper
// could not prove. The contract is docs/row-state-endpoint.md.
func RowState(reader RowStateReader) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		// Checked FIRST, matching Open and FlaggedStates: a non-loopback caller
		// learns nothing about the route.
		if !pkg.LoopbackRequest(req) {
			resp.WriteHeader(http.StatusForbidden)
			return
		}
		if req.Method != http.MethodGet {
			resp.Header().Set("Allow", "GET")
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		if reader == nil {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "row-state route is not configured"))
			return
		}
		query := req.URL.Query()
		result, err := reader.Serve(ctx, pkg.RowStateRequest{
			Vault: query.Get("vault"),
			Kind:  query.Get("kind"),
			Name:  query.Get("name"),
		})
		if err != nil {
			if errors.Is(err, pkg.ErrInvalidRowStateRequest) {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		writeJSON(resp, http.StatusOK, result)
	})
}
