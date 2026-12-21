// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Panes serves GET /api/1.0/panes — the live WezTerm pane listing.
//
// It is the read half of the pane surface attention-controller reaches through
// this daemon instead of shelling out to the WezTerm CLI itself. The response is
// `{"panes": [{"window_id", "tab_id", "pane_id", "title", "tty_name"}, ...]}`.
//
// A failure is a 500, never an empty list: "no panes" and "could not ask" are
// different facts, and a consumer that read a failed probe as an empty fleet would
// mark every recorded pane unroutable on a question it never got answered.
func Panes(driver pkg.PaneDriver) http.Handler {
	// The listing is polled in a burst (one request per session), so a short
	// reuse window collapses the burst to one `wezterm cli list` spawn. Only this
	// read route is cached; Pane's activate/kill/text use the raw driver.
	driver = pkg.NewCachedPaneLister(driver, pkg.PaneListCacheTTL, nil)
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		// A slow mux may take up to the driver's 120 s list budget; the server's
		// 60 s write timeout would cut the response first and the caller would read
		// a transport error instead of the listing.
		if err := clearWriteDeadline(ctx, resp); err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		panes, err := driver.List(ctx)
		if err != nil {
			writeError(resp, statusFor(err), err)
			return
		}
		if panes == nil {
			panes = []pkg.PaneRecord{}
		}
		writeJSON(resp, http.StatusOK, map[string]any{"panes": panes})
	})
}

// Pane serves /api/1.0/panes/{pane_id}/{action} — the write and read-text half.
//
// Actions:
//
//	POST …/{id}/activate  — bring the pane forward (cross-window raise)
//	POST …/{id}/kill       — close the pane
//	GET  …/{id}/text       — read the pane's text (?escapes=1 keeps SGR/OSC;
//	                          ?scrollback=N starts N lines above the visible screen)
//	POST …/{id}/text       — type text into the pane WITHOUT submitting it
//
// `text` is deliberately not `send`: the delivery path types the answer, then
// sends Enter separately once the text is drawn, because one burst lets the TUI
// swallow the carriage return.
func Pane(driver pkg.PaneDriver) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if err := clearWriteDeadline(ctx, resp); err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		rest := strings.TrimPrefix(req.URL.Path, "/api/1.0/panes/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeError(resp, http.StatusBadRequest, errors.Errorf(ctx, "pane id missing"))
			return
		}
		paneID, err := strconv.Atoi(parts[0])
		if err != nil {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "pane id %q is not an integer", parts[0]))
			return
		}
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		switch action {
		case "activate":
			handlePaneActivate(ctx, resp, req, driver, paneID)
		case "kill":
			handlePaneKill(ctx, resp, req, driver, paneID)
		case "text":
			handlePaneText(ctx, resp, req, driver, paneID)
		default:
			writeError(resp, http.StatusNotFound,
				errors.Errorf(ctx, "unknown pane action %q", action))
		}
	})
}

// Tab serves /api/1.0/tabs/{tab_id}/activate — the tab-level sibling of Pane's
// activate action for callers that hold a tab id rather than a pane id.
//
// A stale tab id maps to 404 through the driver's live-listing resolution, the
// same contract the pane activate route has.
func Tab(driver pkg.PaneDriver) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if err := clearWriteDeadline(ctx, resp); err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		rest := strings.TrimPrefix(req.URL.Path, "/api/1.0/tabs/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeError(resp, http.StatusBadRequest, errors.Errorf(ctx, "tab id missing"))
			return
		}
		tabID, err := strconv.Atoi(parts[0])
		if err != nil {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "tab id %q is not an integer", parts[0]))
			return
		}
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		if len(parts) > 2 {
			writeError(resp, http.StatusNotFound,
				errors.Errorf(ctx, "unknown tab action %q", strings.Join(parts[1:], "/")))
			return
		}
		switch action {
		case "activate":
			handleTabActivate(ctx, resp, req, driver, tabID)
		default:
			writeError(resp, http.StatusNotFound,
				errors.Errorf(ctx, "unknown tab action %q", action))
		}
	})
}

func handleTabActivate(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	driver pkg.PaneDriver,
	tabID int,
) {
	if req.Method != http.MethodPost {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if err := driver.ActivateTab(ctx, tabID); err != nil {
		writeError(resp, statusFor(err), err)
		return
	}
	writeJSON(resp, http.StatusOK, map[string]string{"status": "activated"})
}

func handlePaneActivate(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	driver pkg.PaneDriver,
	paneID int,
) {
	if req.Method != http.MethodPost {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if err := driver.Activate(ctx, paneID); err != nil {
		writeError(resp, statusFor(err), err)
		return
	}
	writeJSON(resp, http.StatusOK, map[string]string{"status": "activated"})
}

func handlePaneKill(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	driver pkg.PaneDriver,
	paneID int,
) {
	if req.Method != http.MethodPost {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if err := driver.Kill(ctx, paneID); err != nil {
		writeError(resp, statusFor(err), err)
		return
	}
	writeJSON(resp, http.StatusOK, map[string]string{"status": "killed"})
}

func handlePaneText(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	driver pkg.PaneDriver,
	paneID int,
) {
	switch req.Method {
	case http.MethodGet:
		escapes := req.URL.Query().Get("escapes") == "1"
		scrollback := 0
		if raw := req.URL.Query().Get("scrollback"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				writeError(resp, http.StatusBadRequest,
					errors.Errorf(ctx, "scrollback %q is not a non-negative integer", raw))
				return
			}
			scrollback = n
		}
		text, err := driver.ReadText(ctx, paneID, escapes, scrollback)
		if err != nil {
			writeError(resp, statusFor(err), err)
			return
		}
		writeJSON(resp, http.StatusOK, map[string]string{"text": text})
	case http.MethodPost:
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			writeError(resp, http.StatusBadRequest,
				errors.Wrapf(ctx, err, "decode body failed"))
			return
		}
		if err := driver.TypeText(ctx, paneID, body.Text); err != nil {
			writeError(resp, statusFor(err), err)
			return
		}
		writeJSON(resp, http.StatusOK, map[string]string{"status": "typed"})
	default:
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
	}
}
