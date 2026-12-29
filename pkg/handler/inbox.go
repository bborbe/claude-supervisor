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
	"github.com/golang/glog"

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

// sessionInbox is the inbox of any session: the supervisor's for a child it holds,
// the tab inbox for an id it does not.
//
// The supervisor keeps refusing a tab session with ErrSessionNotFound. The fleet
// verbs rely on that refusal to tell the two apart, so the choice is made here.
type sessionInbox struct {
	supervisor pkg.Supervisor
	tabs       pkg.TabInbox
}

func (s sessionInbox) enqueue(
	ctx context.Context,
	id string,
	request pkg.InboxRequest,
) (pkg.InboxItem, bool, error) {
	if item, ok := s.repeated(ctx, id, request.AnswerID); ok {
		return item, true, nil
	}
	item, deduplicated, err := s.supervisor.Enqueue(ctx, id, request)
	switch {
	case s.tabs == nil:
	case errors.Is(err, pkg.ErrSessionNotFound):
		return s.tabs.Enqueue(ctx, id, request)
	case errors.Is(err, pkg.ErrSessionExited):
		// The child ended, but the same session may have been resumed in a tab.
		tabItem, repeated, tabErr := s.tabs.Enqueue(ctx, id, request)
		if !errors.Is(tabErr, pkg.ErrSessionNotFound) {
			return tabItem, repeated, tabErr
		}
	}
	return item, deduplicated, err
}

// repeated looks for the answer on both sides. Each side finds its own repeats, but
// a session that is resumed as the other kind would get an answer a second time.
func (s sessionInbox) repeated(ctx context.Context, id string, answerID string) (pkg.InboxItem, bool) {
	if s.tabs == nil || answerID == "" {
		return pkg.InboxItem{}, false
	}
	items, err := s.items(ctx, id)
	if err != nil {
		if !errors.Is(err, pkg.ErrSessionNotFound) {
			glog.Warningf("search the inbox of %s for a repeated answer failed: %v", id, err)
		}
		return pkg.InboxItem{}, false
	}
	return pkg.RepeatedInboxAnswer(items, answerID)
}

func (s sessionInbox) items(ctx context.Context, id string) ([]pkg.InboxItem, error) {
	items, err := s.supervisor.Inbox(ctx, id)
	if s.tabs == nil || (err != nil && !errors.Is(err, pkg.ErrSessionNotFound)) {
		return items, err
	}
	tabItems, tabErr := s.tabs.Inbox(ctx, id)
	switch {
	case err != nil:
		return tabItems, tabErr
	case tabErr != nil:
		// The supervisor has answered. A tab side that cannot be read must not take
		// that away from the caller of a headless session.
		if !errors.Is(tabErr, pkg.ErrSessionNotFound) {
			glog.Warningf("read tab inbox of %s failed: %v", id, tabErr)
		}
		return items, nil
	}
	// A child that was later resumed in a tab: its own items are the older ones.
	return append(append([]pkg.InboxItem{}, items...), tabItems...), nil
}

// handleInbox records an item for a session (POST) and lists what the session
// retains (GET).
//
// POST answers 202 rather than 200 because recording is all it promises: the
// item is written when the session can take it, which may be now or after a long
// turn, and the returned state says which.
func handleInbox(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	inbox sessionInbox,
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
		handleInboxPost(ctx, resp, req, inbox, id)
	case http.MethodGet:
		items, err := inbox.items(ctx, id)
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
	inbox sessionInbox,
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
	item, deduplicated, err := inbox.enqueue(ctx, id, pkg.InboxRequest{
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
