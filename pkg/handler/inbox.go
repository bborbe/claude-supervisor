// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

type inboxRequest struct {
	Text string `json:"text"`
	// ExpiresInSeconds is optional; zero or absent means the supervisor's default.
	ExpiresInSeconds int64 `json:"expires_in_seconds"`
	// AnswerID is the attention answer generation this message carries, when it
	// carries one. It makes the message idempotent: a repeated message with the
	// same answer id is recorded once and delivered once.
	AnswerID string `json:"answer_id"`
}

// maxInboxExpirySeconds is the largest expiry that still fits a time.Duration.
// A larger value would overflow into a negative one and be refused with a
// message about a sign the caller never sent.
const maxInboxExpirySeconds = int64(1<<63-1) / int64(time.Second)

// handleInbox records an item for a headless child (POST) and lists what the
// child retains (GET).
//
// POST answers 202 rather than 200 because recording is all it promises: the
// item is written to the child at the next turn boundary, which may be now or
// after a long turn, and the returned state says which.
func handleInbox(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	supervisor pkg.Supervisor,
	id string,
) {
	// Every session route clears the server's WriteTimeout before doing any work.
	// The invariant is universal across the table in Routes — never per-row
	// judgement — so a route that forgets it fails the parity test.
	if err := clearWriteDeadline(ctx, resp); err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	switch req.Method {
	case http.MethodPost:
		handleInboxPost(ctx, resp, req, supervisor, id)
	case http.MethodGet:
		items, err := supervisor.Inbox(ctx, id)
		if err != nil {
			writeError(resp, statusFor(err), err)
			return
		}
		// An empty inbox is an empty list on the wire. A nil slice would encode as
		// `null`, which a client iterating the field has to special-case.
		if items == nil {
			items = []pkg.InboxItem{}
		}
		writeJSON(resp, http.StatusOK, map[string]any{"items": items})
	default:
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
	}
}

func handleInboxPost(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	supervisor pkg.Supervisor,
	id string,
) {
	var body inboxRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		writeError(resp, http.StatusBadRequest, errors.Wrapf(ctx, err, "decode body failed"))
		return
	}
	// The same test the supervisor applies, so a whitespace-only text is refused
	// here with the same answer rather than one layer further in.
	if strings.TrimSpace(body.Text) == "" {
		writeError(resp, http.StatusBadRequest, errors.Errorf(ctx, "text is required"))
		return
	}
	if body.ExpiresInSeconds < 0 || body.ExpiresInSeconds > maxInboxExpirySeconds {
		writeError(resp, http.StatusBadRequest,
			errors.Errorf(ctx, "expires_in_seconds %d is out of range", body.ExpiresInSeconds))
		return
	}
	item, deduplicated, err := supervisor.Enqueue(ctx, id, pkg.InboxRequest{
		Text:      body.Text,
		ExpiresIn: time.Duration(body.ExpiresInSeconds) * time.Second,
		AnswerID:  body.AnswerID,
	})
	if err != nil {
		writeError(resp, statusFor(err), err)
		return
	}
	writeJSON(resp, http.StatusAccepted, map[string]any{
		"item":         item,
		"deduplicated": deduplicated,
	})
}
