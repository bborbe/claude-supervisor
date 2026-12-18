// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"
	"strconv"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// WeztermPanes returns the live panes keyed by pane id, or an error.
//
// A nil map with an error is the Python's `None`: a failed read cannot prove a pane
// is gone any more than it can prove one is live, so no caller may read it as "no
// panes exist". An empty, non-nil map is the distinct "no panes" answer. That
// distinction is why IsLive treats nil and `{}` differently, and it is why this
// returns an error rather than an empty map on failure.
//
// The timeout is the caller's: the Python's own 120 s / 30 s retry budget exists to
// survive a contended mux inside a 60 s poll loop, and a caller that already owns a
// context should not have a second budget underneath it.
//
// The listing comes from the claude-wrapper pane route (GET /api/1.0/panes), the
// single owner of the WezTerm CLI. This mirrors `wezterm_panes()` in
// `scripts/who-needs-me.py`.
func WeztermPanes(ctx context.Context) (map[string]Pane, error) {
	panes, err := paneclient.FromEnv().List(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read wrapper panes")
	}
	byID := make(map[string]Pane, len(panes))
	for _, pane := range panes {
		byID[strconv.Itoa(pane.PaneID)] = Pane{
			PaneID: pane.PaneID,
			Title:  pane.Title,
		}
	}
	return byID, nil
}
