// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// FlaggedStatesSource answers one family tick's last row-state classification.
type FlaggedStatesSource interface {
	FlaggedStates() (pkg.FlaggedStatesSnapshot, bool)
}

// flaggedStatesFamily is one family's entry in the payload.
type flaggedStatesFamily struct {
	pkg.FlaggedStatesSnapshot
	// Ticked is false for a family whose tick has not classified yet. Its counts
	// then carry no meaning — they are zero because nothing has been counted, not
	// because nothing is broken — so a reader must gate on THIS field before
	// reading a count. The whole-response 503 covers the case where no family has
	// ticked; this one marks a family that is behind its siblings.
	Ticked bool `json:"ticked"`
}

// NewFlaggedStatesHandler serves GET /api/1.0/flagged-states: for every vault
// family's tick, the per-state counts and the classified rows from its last tick.
//
// One entry per family, never a merged total — each tick's population is its own
// vault family, so a sum across families would match no single listing.
//
// Before ANY family has ticked it answers 503 `no-tick-yet` rather than an empty
// or all-zero body. That body would read as "nothing is broken", the one wrong
// answer a broken-row count must never give.
func NewFlaggedStatesHandler(sources ...FlaggedStatesSource) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		// Checked FIRST, matching Openable: a non-loopback caller learns nothing.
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
		families := make([]flaggedStatesFamily, 0, len(sources))
		anyTicked := false
		for _, source := range sources {
			snapshot, ticked := source.FlaggedStates()
			if !ticked {
				// Name the family and carry no rows. The counts stay zero, which
				// `Ticked: false` marks as unmeasured rather than as a reading.
				snapshot = pkg.FlaggedStatesSnapshot{Family: snapshot.Family}
			}
			anyTicked = anyTicked || ticked
			families = append(families, flaggedStatesFamily{
				FlaggedStatesSnapshot: snapshot,
				Ticked:                ticked,
			})
		}
		if !anyTicked {
			writeJSON(resp, http.StatusServiceUnavailable, map[string]any{
				"error": map[string]string{
					"code":    "no-tick-yet",
					"message": "no flagged tick has classified its rows yet",
				},
			})
			return
		}
		writeJSON(resp, http.StatusOK, map[string]any{"families": families})
	})
}
