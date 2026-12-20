// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Dtach serves /api/1.0/dtach/text — the dtach-socket-addressed sibling of the
// pane text route.
//
// A dtach-wrapped session that is detached has no WezTerm pane to address by
// pane id: the dtach socket is its terminal. GET reads the session's text (the
// transcript tail, since no pane renders the screen), POST copies text into the
// session (`dtach -p`).
func Dtach(driver pkg.PaneDriver) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if err := clearWriteDeadline(ctx, resp); err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		action := strings.Trim(strings.TrimPrefix(req.URL.Path, "/api/1.0/dtach/"), "/")
		if action != "text" {
			writeError(resp, http.StatusNotFound,
				errors.Errorf(ctx, "unknown dtach action %q", action))
			return
		}
		switch req.Method {
		case http.MethodGet:
			socket := req.URL.Query().Get("socket")
			if socket == "" {
				writeError(resp, http.StatusBadRequest, errors.New(ctx, "socket parameter missing"))
				return
			}
			text, err := driver.DtachReadText(ctx, socket)
			if err != nil {
				writeError(resp, statusFor(err), err)
				return
			}
			writeJSON(resp, http.StatusOK, map[string]string{"text": text})
		case http.MethodPost:
			var body struct {
				Socket string `json:"socket"`
				Text   string `json:"text"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				writeError(resp, http.StatusBadRequest,
					errors.Wrapf(ctx, err, "decode body failed"))
				return
			}
			if body.Socket == "" {
				writeError(resp, http.StatusBadRequest, errors.New(ctx, "socket is required"))
				return
			}
			if err := driver.DtachSend(ctx, body.Socket, body.Text); err != nil {
				writeError(resp, statusFor(err), err)
				return
			}
			writeJSON(resp, http.StatusOK, map[string]string{"status": "typed"})
		default:
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
		}
	})
}
