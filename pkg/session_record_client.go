// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// ErrNotSessionWriter is the store's refusal of a write from a process that is
// not the session's own writer.
var ErrNotSessionWriter = stderrors.New("session record writer refused")

const (
	// SessionRecordPath is the session-record route on attention-controller.
	SessionRecordPath = "/api/1.0/session-record"

	// ChildTokenHeader carries the token minted for this child at spawn.
	ChildTokenHeader = "X-Child-Token" //nolint:gosec // a header name, not a credential

	// ChildSessionHeader names the session the child token was minted for.
	//
	// It is sent beside the token because Claude Code strips
	// CLAUDE_CODE_SESSION_ID from a spawned child, so the id cannot be read from
	// the child's environment. The pair is what the controller checks.
	ChildSessionHeader = "X-Child-Session"
)

// sessionRecordTimeout bounds one record write.
const sessionRecordTimeout = 10 * time.Second

// SessionRecordWriter posts the observed half of a session's record.
type SessionRecordWriter interface {
	// Post writes one record, authenticated as the session's own writer.
	//
	// A token that does not belong to this session is refused by the store with
	// 403 and the record is left unchanged — see ErrNotSessionWriter.
	Post(ctx context.Context, token string, record ObservedRecord) error
}

// NewSessionRecordWriter creates a writer backed by attention-controller.
func NewSessionRecordWriter(baseURL string, httpClient *http.Client) SessionRecordWriter {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: sessionRecordTimeout}
	}
	return &sessionRecordWriter{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
	}
}

type sessionRecordWriter struct {
	baseURL    string
	httpClient *http.Client
}

// Post writes one record and reports a refusal distinctly.
func (w *sessionRecordWriter) Post(ctx context.Context, token string, record ObservedRecord) error {
	if w.baseURL == "" {
		return errors.Errorf(ctx, "no attention-controller endpoint configured")
	}
	if record.SessionID == "" {
		return errors.Errorf(ctx, "refusing to write a record with no session id")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal session record failed")
	}
	url := w.baseURL + SessionRecordPath + "/" + record.SessionID + "/observed"
	// The attribution line, matching the heartbeat client's. A record alone proves
	// nothing — the store writes one whoever POSTs it, so a hand-run curl
	// reproduces it identically. This line is what ties the write to THIS process.
	log.Printf("claude-wrapper: POST %s session_id=%s", SessionRecordPath, record.SessionID)
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, url, bytes.NewReader(encoded),
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "build session record request failed")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(ChildTokenHeader, token)
	request.Header.Set(ChildSessionHeader, record.SessionID)

	resp, err := w.httpClient.Do(request)
	if err != nil {
		return errors.Wrapf(ctx, err, "post session record failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)

	// ⚠️ A 403 is not a malformed request: the body may be perfectly well formed
	// and still be the wrong writer's. It is reported as its own error so a
	// caller can tell "this daemon is not the session's writer" from "the store
	// is unhappy", which are different repairs.
	if resp.StatusCode == http.StatusForbidden {
		return errors.Wrapf(
			ctx, ErrNotSessionWriter,
			"session record write for %q was refused", record.SessionID,
		)
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return errors.Errorf(
			ctx, "session record post answered %d", resp.StatusCode,
		)
	}
	return nil
}
