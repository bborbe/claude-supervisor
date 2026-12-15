// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package contextusage

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// LiveSessions adapts `pkg.LiveSessionIDs` to the report's contract.
//
// ⚠️ **`nil` on an unreadable registry, not an empty set.** The report keeps every record
// when the set is nil, because a session that cannot be checked is not proven gone; an
// empty set would sweep every row.
func LiveSessions(registryDir string) map[string]bool {
	ids, ok := pkg.LiveSessionIDs(registryDir)
	if !ok {
		return nil
	}
	return ids
}

// LivePanes adapts `wnmsurface.WeztermPanes` to the report's contract.
//
// ⚠️ **`nil` on a failed query, not an empty set** — the same distinction: a `wezterm cli
// list` that errored cannot prove a pane is gone, so the report renders `?` rather than
// `—` with `phantom`.
func LivePanes(ctx context.Context) map[string]bool {
	panes, err := wnmsurface.WeztermPanes(ctx)
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(panes))
	for id := range panes {
		out[id] = true
	}
	return out
}
