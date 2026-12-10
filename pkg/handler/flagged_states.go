// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// abstentionNoTickYet names a family that has neither ticked nor abstained yet.
// It is distinct from the tick's own `no-read-since-start`: the first says nothing
// has run, the second says a tick ran on a set this process did not read.
const abstentionNoTickYet = "no-tick-yet"

// FlaggedStatesSource answers one family tick's last row-state classification,
// and why this process has published none when it has not.
type FlaggedStatesSource interface {
	FlaggedStates() (pkg.FlaggedStatesSnapshot, bool)
	FlaggedAbstention() string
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
		// Each entry is a map, not a struct, so an aggregate key is genuinely ABSENT
		// for a family with no measurement. A zero-valued struct field serialises
		// regardless, and a `total: 0` a consumer cannot tell from a real zero is
		// exactly the wrong answer this endpoint exists to prevent.
		families := make([]map[string]any, 0, len(sources))
		// ran is true once ANY family has ticked, whether it published a count or
		// abstained. A family that abstained HAS ticked — it classified rows and
		// withheld a count the set did not support — so the whole-response 503 must
		// not swallow it. `no-tick-yet` answers "nothing has run", and an abstaining
		// fleet is not that: collapsing the two leaves a reader unable to tell a
		// refusal to publish from a tick that never happened.
		ran := false
		for _, source := range sources {
			snapshot, ticked := source.FlaggedStates()
			abstention := source.FlaggedAbstention()
			entry := map[string]any{
				"family":    snapshot.Family,
				"ticked":    ticked,
				"ticked_at": snapshot.TickedAt,
			}
			if ticked {
				rows := snapshot.Rows
				if rows == nil {
					// A genuine empty tick serialises `[]`, not `null`.
					rows = []pkg.RowStateEntry{}
				}
				entry["counts"] = snapshot.Counts
				entry["total"] = snapshot.Total
				entry["rows"] = rows
			} else {
				// No measurement: name why, and carry no aggregate at all. The
				// tick's own reason when it abstained, otherwise the family simply
				// has not run yet.
				abstained := abstention
				if abstained == "" {
					abstained = abstentionNoTickYet
				}
				entry["abstained"] = abstained
			}
			// An abstention names a tick that ran; an empty one means the family has
			// never ticked, which is the only state `no-tick-yet` may report.
			ran = ran || ticked || abstention != ""
			families = append(families, entry)
		}
		if !ran {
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
