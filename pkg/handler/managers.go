// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Managers serves the per-manager lifecycle census.
//
// GET only, no parameters. It answers every live goal and topic manager with
// exactly one bucket each — WORKING, WAIT-OPERATOR, WAIT-EXTERNAL, READY-CLOSE or
// UNRESOLVED — so a consumer reads which managers still have work instead of
// re-deriving it from the task pages. The contract is docs/manager-census.md.
//
// The body is whatever pkg.ManagerCensus serves, written verbatim: the
// `manager_census` tool on the fleet face returns the same value, so the two
// faces cannot disagree about a manager.
//
// The census is computed per request, not cached. One census scans each vault's
// `25 Tasks/` once (measured 2026-11-29: 2.4 s for 14,034 pages), which is inside
// the server's write deadline; a failure of a source the whole census stands on
// is a 500, never an empty list — an empty list would read as "no managers".
func Managers(census pkg.ManagerCensus) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		if census == nil {
			writeError(resp, http.StatusInternalServerError,
				errors.Errorf(ctx, "manager census is not wired"))
			return
		}
		body, err := census.Serve(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		if _, err := resp.Write(body); err != nil { //nolint:gosec // served as application/json, not HTML
			_ = err // the client went away; nothing useful to do with it
		}
	})
}
