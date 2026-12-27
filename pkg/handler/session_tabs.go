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

// sessionAttachResponse is the body of POST /api/1.0/sessions/{id}/attach.
type sessionAttachResponse struct {
	SessionID string `json:"session_id"`
	PaneID    int    `json:"pane_id"`
	// Opened is true when a new tab was opened, false when an existing one was
	// focused.
	Opened bool `json:"opened"`
}

// sessionDetachResponse is the body of POST /api/1.0/sessions/{id}/detach.
type sessionDetachResponse struct {
	SessionID   string `json:"session_id"`
	ClosedPanes []int  `json:"closed_panes"`
}

// handleAttach shows a running session in a WezTerm tab: the one it has, or a new
// one attached to its dtach socket.
func handleAttach(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	id string,
	extras SessionExtras,
) {
	if !sessionTabsReady(ctx, resp, req, extras) {
		return
	}
	result, err := extras.SessionTabs.Attach(ctx, id)
	if err != nil {
		writeSessionTabError(ctx, resp, err, "attach-failed")
		return
	}
	writeJSON(resp, http.StatusOK, sessionAttachResponse{
		SessionID: id,
		PaneID:    result.PaneID,
		Opened:    result.Opened,
	})
}

// handleDetach closes a session's WezTerm tab and leaves the session running.
func handleDetach(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	id string,
	extras SessionExtras,
) {
	if !sessionTabsReady(ctx, resp, req, extras) {
		return
	}
	closed, err := extras.SessionTabs.Detach(ctx, id)
	if err != nil {
		writeSessionTabError(ctx, resp, err, "detach-failed")
		return
	}
	writeJSON(resp, http.StatusOK, sessionDetachResponse{SessionID: id, ClosedPanes: closed})
}

// sessionTabsReady answers the request itself and returns false when the route
// cannot run.
func sessionTabsReady(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	extras SessionExtras,
) bool {
	if err := clearWriteDeadline(ctx, resp); err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return false
	}
	if req.Method != http.MethodPost {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return false
	}
	// A web page elsewhere can send this machine a plain POST. Its Origin names it.
	if !pkg.LoopbackRequest(req) {
		writeError(resp, http.StatusForbidden,
			errors.Errorf(ctx, "only a request from this machine may open or close a tab"))
		return false
	}
	if extras.SessionTabs == nil {
		writeError(resp, http.StatusServiceUnavailable,
			errors.Errorf(ctx, "session tab routes are not configured"))
		return false
	}
	return true
}

// writeSessionTabError answers a refusal with 404 (session gone) or 409, and any
// other failure with 502 under token.
func writeSessionTabError(
	ctx context.Context,
	resp http.ResponseWriter,
	err error,
	token string,
) {
	var refusal *pkg.SessionTabRefusedError
	if errors.As(err, &refusal) {
		status := http.StatusConflict
		if refusal.Token == pkg.SessionTabGone {
			status = http.StatusNotFound
		}
		writeError(resp, status, refusal)
		return
	}
	writeError(resp, http.StatusBadGateway, errors.Wrap(ctx, err, token))
}
