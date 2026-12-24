// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// sessionJumpResponse is the body of POST /api/1.0/sessions/{id}/jump.
type sessionJumpResponse struct {
	SessionID string `json:"session_id"`
	PaneID    string `json:"pane_id"`
	Activated bool   `json:"activated"`
	// Terminal and TTY name the tab a jump focused outside WezTerm. PaneID is
	// empty then.
	Terminal string `json:"terminal,omitempty"`
	TTY      string `json:"tty,omitempty"`
}

// handleJump focuses the WezTerm pane a session's terminal is attached to.
//
// It uses the daemon's own WezTerm client, the same one the open endpoint's
// jump branch uses, so no shared jump credential is read or proxied. The pane
// id is resolved from the registry pid and wezterm's own list. Only a session no
// WezTerm pane shows falls back to focusOtherTerminal.
func handleJump(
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
	if req.Method != http.MethodPost {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if extras.Registry == nil || extras.Joiner == nil || extras.Tabs == nil {
		writeError(resp, http.StatusServiceUnavailable,
			errors.Errorf(ctx, "jump route is not configured"))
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
		focusOtherTerminal(ctx, resp, id, entry.PID, extras.OtherTerminal)
		return
	}
	if err := extras.Tabs.Activate(ctx, paneID); err != nil {
		writeError(resp, http.StatusBadGateway,
			errors.Wrapf(ctx, err, "jump-failed: could not activate pane %s", paneID))
		return
	}
	writeJSON(resp, http.StatusOK, sessionJumpResponse{
		SessionID: id,
		PaneID:    paneID,
		Activated: true,
	})
}

// focusOtherTerminal answers a jump to a session no WezTerm pane shows: it focuses
// the session's tab in another terminal, or answers no-pane when none has it.
func focusOtherTerminal(
	ctx context.Context,
	resp http.ResponseWriter,
	id string,
	pid int,
	terminal pkg.OtherTerminal,
) {
	var focused *pkg.OtherTerminalFocus
	if terminal != nil {
		var err error
		focused, err = terminal.Focus(ctx, pid)
		if err != nil {
			writeError(resp, http.StatusBadGateway,
				errors.Wrapf(ctx, err, "jump-failed: could not focus session %s", id))
			return
		}
	}
	if focused == nil {
		writeError(resp, http.StatusNotFound,
			errors.Errorf(ctx, "no-pane: session %q has no pane", id))
		return
	}
	writeJSON(resp, http.StatusOK, sessionJumpResponse{
		SessionID: id,
		Activated: true,
		Terminal:  focused.Terminal,
		TTY:       focused.TTY,
	})
}
