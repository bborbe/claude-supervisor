// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	defaultTypingTurnSeconds = 15
	maxTypingTurnSeconds     = 60
)

type typingTurnRequest struct {
	// Seconds is how long the turn may last. Zero or absent means the default.
	Seconds int `json:"seconds"`
}

// typingTurnRoute is the row for programs that press keys in a tab session.
func typingTurnRoute(turns pkg.TypingTurns) Route {
	return Route{
		Action: "typing-turn",
		Handle: func(
			ctx context.Context, resp http.ResponseWriter, req *http.Request,
			id string, turnID string,
		) {
			handleTypingTurn(ctx, resp, req, turns, id, turnID)
		},
		SequencerFree: "holds the session lock for its caller; runs no turn",
	}
}

// handleTypingTurn takes a session's typing turn (POST) and gives it back
// (DELETE /typing-turn/{turn-id}).
func handleTypingTurn(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	turns pkg.TypingTurns,
	id string,
	turnID string,
) {
	if err := clearWriteDeadline(ctx, resp); err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if turns == nil {
		writeError(resp, http.StatusServiceUnavailable, errors.Errorf(ctx, "typing turns are not available"))
		return
	}
	switch {
	case req.Method == http.MethodPost && turnID == "":
		body := typingTurnRequest{}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(resp, http.StatusBadRequest, errors.Wrapf(ctx, err, "decode body failed"))
			return
		}
		if body.Seconds == 0 {
			body.Seconds = defaultTypingTurnSeconds
		}
		if body.Seconds < 0 || body.Seconds > maxTypingTurnSeconds {
			writeError(resp, http.StatusBadRequest, errors.Errorf(ctx,
				"seconds %d is out of range, at most %d", body.Seconds, maxTypingTurnSeconds))
			return
		}
		turn, err := turns.Take(ctx, id, time.Duration(body.Seconds)*time.Second)
		if err != nil {
			writeError(resp, statusFor(err), err)
			return
		}
		writeJSON(resp, http.StatusOK, map[string]any{"turn_id": turn, "seconds": body.Seconds})
	case req.Method == http.MethodDelete && turnID != "":
		writeJSON(resp, http.StatusOK, map[string]any{"returned": turns.Return(id, turnID)})
	default:
		writeError(resp, http.StatusMethodNotAllowed, errors.Errorf(ctx, "method %q not allowed", req.Method))
	}
}
