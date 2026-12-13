// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

// IsLive reports whether a row's session is not provably finished AND its pane
// still exists.
//
// Both conditions are necessary, and the pane clause is the subtle one:
//
//   - a nil pane map is an UNREADABLE `wezterm cli list`. It cannot prove a pane is
//     gone, so the row is kept.
//   - an empty (non-nil) map is a real "no panes exist" answer and drops every row
//     that has a pane.
//   - a store-vouched row carrying an empty pane is exempt from the pane clause. A
//     headless worker owns no pane by construction, and the store already decided
//     that row's liveness server-side; re-judging it here dropped every gate such a
//     worker raised.
//
// `quiet` is the set of session ids that are provably finished (see
// QuietSessionIDs). An empty set drops nothing.
//
// This mirrors `is_live()` in `scripts/who-needs-me.py`.
func IsLive(rec Record, panes map[string]Pane, quiet map[string]struct{}) bool {
	if panes != nil {
		if _, ok := panes[rec.Pane]; !ok {
			if rec.Pane != "" || !rec.StoreVouched {
				return false
			}
		}
	}
	return len(quiet) == 0 || !contains(quiet, rec.SessionID)
}

func contains(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}
