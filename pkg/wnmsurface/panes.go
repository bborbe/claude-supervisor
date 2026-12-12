// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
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
// This mirrors `wezterm_panes()` in `scripts/who-needs-me.py`.
func WeztermPanes(ctx context.Context) (map[string]Pane, error) {
	output, err := exec.CommandContext(ctx, "wezterm", "cli", "list", "--format", "json").Output()
	if err != nil {
		glog.V(2).Infof("wezterm cli list failed: %v", err)
		return nil, errors.Wrapf(ctx, err, "read wezterm panes")
	}
	var panes []Pane
	if err := json.Unmarshal(output, &panes); err != nil {
		glog.Warningf("wezterm cli list returned unparseable output: %v", err)
		return nil, errors.Wrapf(ctx, err, "parse wezterm panes")
	}
	byID := make(map[string]Pane, len(panes))
	for _, pane := range panes {
		byID[strconv.Itoa(pane.PaneID)] = pane
	}
	return byID, nil
}
