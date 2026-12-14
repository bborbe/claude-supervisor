// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

// OpenableSource answers the flagged tick's per-row open decision.
type OpenableSource interface {
	Openable(ctx context.Context) ([]pkg.OpenableEntry, error)
}

// NewMultiOpenableHandler serves GET /api/1.0/openable for a daemon that runs one
// tick per vault family, concatenating every family's verdict into one payload.
func NewMultiOpenableHandler(sources ...OpenableSource) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		// Checked FIRST, matching Open: a non-loopback caller learns nothing.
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
		entries := make([]pkg.OpenableEntry, 0, 128)
		// One family's failure must not blank the other family's verdicts: the
		// board reads this route to badge held rows, and a 500 for the whole
		// payload hides rows the daemon answered correctly. The failure is logged
		// and reported only when NO family answered.
		var firstErr error
		for _, source := range sources {
			rows, err := source.Openable(ctx)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				glog.Warningf("openable: a vault family failed, serving the rest: %v", err)
				continue
			}
			// A row this tick does not serve belongs to the tick that does; it is
			// reported there with its real verdict, so appending it here would
			// list every row twice and make the payload read as if half of it
			// were unreachable.
			for _, row := range rows {
				if row.Reason == pkg.ReasonForeignVault {
					continue
				}
				entries = append(entries, row)
			}
		}
		if len(entries) == 0 && firstErr != nil {
			writeError(resp, http.StatusInternalServerError, firstErr)
			return
		}
		writeJSON(resp, http.StatusOK, map[string]any{"rows": entries})
	})
}

// Openable serves GET /api/1.0/openable, the read half of the open decision.
//
// It reports, for every candidate row, whether the tick would open it this cycle
// and — when held — the tick's own reason token, so a manager reads one
// deterministic verdict instead of hunting the vault and the wrapper log. The
// tick and this handler share one decision function (FlaggedTick.Openable →
// classify), so they cannot route the same row two ways.
func Openable(source OpenableSource) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		// Checked FIRST, matching Open: a non-loopback caller learns nothing.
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
		entries, err := source.Openable(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		writeJSON(resp, http.StatusOK, map[string]any{"rows": entries})
	})
}
