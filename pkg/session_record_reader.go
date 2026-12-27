// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"strings"
)

// SessionRecordLiveness is one session-record store row's liveness view: the
// store's own freshness verdict and the activity the record carries.
//
// Activity is the store's PROJECTED activity: a stale record reads `unknown`,
// never its last written word, so a stale `idle` cannot be read as a live
// session waiting for a prompt.
type SessionRecordLiveness struct {
	// SessionID is the record's session id.
	SessionID string
	// Live is the store's freshness verdict: observed_at inside its 60 s window.
	Live bool
	// Activity is the record's projected activity word; a stale record reads
	// `unknown`.
	Activity string
}

// SessionRecordReader reads the session-record store's liveness view.
//
// The store is the one record the contract names for the liveness read
// (`attention-controller/docs/session-record.md`): a session's own writer posts
// its activity there, and an interactive tab's record is the only liveness
// channel it has — the heartbeat poster skips a tab the tab record writer owns,
// and a fresh-started tab carries no session id on its command line, so neither
// the heartbeat row nor the process-table holder scan can see it.
//
// ⚠️ An error is "the store could not be read" and is never folded into an
// empty list: an empty list is a positive claim that no session has a record.
type SessionRecordReader interface {
	// Records returns every record the store serves — live and stale alike.
	Records(ctx context.Context) ([]SessionRecordLiveness, error)
}

// NewSessionRecordReader creates a SessionRecordReader backed by attention-controller.
func NewSessionRecordReader(baseURL string, httpClient *http.Client) SessionRecordReader {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: heartbeatTimeout}
	}
	return &sessionRecordReader{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
	}
}

type sessionRecordReader struct {
	baseURL    string
	httpClient *http.Client
}

// Records reads the session-record list route.
//
// Only the three fields the oracle decides from are decoded: the store answers
// the full record, but a liveness read has no business carrying an owner, a
// question or a transcript offset further than it needs them.
func (r *sessionRecordReader) Records(ctx context.Context) ([]SessionRecordLiveness, error) {
	var wire []struct {
		SessionID string `json:"session_id"`
		Live      bool   `json:"live"`
		Activity  string `json:"activity"`
	}
	if err := readJSONArray(ctx, r.httpClient, r.baseURL, SessionRecordPath, &wire); err != nil {
		return nil, err
	}
	rows := make([]SessionRecordLiveness, 0, len(wire))
	for _, row := range wire {
		rows = append(rows, SessionRecordLiveness{
			SessionID: row.SessionID,
			Live:      row.Live,
			Activity:  row.Activity,
		})
	}
	return rows, nil
}
