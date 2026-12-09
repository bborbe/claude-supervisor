// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/errors"
)

// sessionPaneResponse is the body of GET /api/1.0/sessions/{id}/pane.
type sessionPaneResponse struct {
	SessionID string `json:"session_id"`
	PaneID    string `json:"pane_id"`
	WindowID  *int   `json:"window_id"`
	TabName   string `json:"tab_name"`
}

// handlePane resolves the WezTerm pane a session's terminal is attached to.
// It replaces the board's own `wezterm cli list` + registry join.
func handlePane(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	id string,
	extras SessionExtras,
) {
	if err := clearWriteDeadline(ctx, resp); err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if req.Method != http.MethodGet {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if extras.Registry == nil || extras.Joiner == nil {
		writeError(resp, http.StatusServiceUnavailable,
			errors.Errorf(ctx, "pane route is not configured"))
		return
	}
	entry, err := findRegistryEntry(ctx, extras.Registry, id)
	if err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if entry == nil {
		writeError(resp, http.StatusNotFound,
			errors.Errorf(ctx, "session %q not found", id))
		return
	}
	paneID, err := paneForEntry(ctx, extras.Joiner, entry)
	if err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if paneID == "" {
		writeError(resp, http.StatusNotFound,
			errors.Errorf(ctx, "no-pane: session %q has no pane", id))
		return
	}
	writeJSON(resp, http.StatusOK, sessionPaneResponse{
		SessionID: id,
		PaneID:    paneID,
		TabName:   entry.Name,
	})
}
