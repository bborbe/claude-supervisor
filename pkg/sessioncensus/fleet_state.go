// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"

	"github.com/bborbe/errors"
)

// branchState maps the classifier's branch to a coverage state. It is total
// over `resolve_branch`'s vocabulary; `skip` is absent here on purpose because
// it carries two meanings, split by the row's own `refused` reasons.
var branchState = map[string]string{
	"jump": "live", "direct": "live",
	"resume": "absent", "create": "absent", "open-manager": "absent",
	"degraded": "unknown", "unknown": "unknown",
	"parked":          "parked",
	"held-owner-live": "held",
}

// rowState answers one row's coverage state, or a named failure. A branch
// outside the map is an error, never a quiet zero.
func rowState(ctx context.Context, row fleetRow) (string, error) {
	if row.Branch == "skip" {
		// A live session with no pane IS live; a manager row is held.
		for _, reason := range row.Refused {
			if reason == "manager-row" {
				return "held", nil
			}
		}
		return "live", nil
	}
	state, ok := branchState[row.Branch]
	if !ok {
		return "", errors.Errorf(ctx, "branch outside the state map: %q", row.Branch)
	}
	return state, nil
}
