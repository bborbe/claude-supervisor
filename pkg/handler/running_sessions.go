// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

// RunningSessions serves GET /api/1.0/running-sessions: every Claude Code session
// running on this machine. Loopback only. Contract: docs/session-page.md.
func RunningSessions(sessions pkg.RunningSessions) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if !runningSessionsReadable(resp, req) {
			return
		}
		list, err := sessions.List(req.Context())
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		writeJSON(resp, http.StatusOK, list)
	})
}

// RunningSessionEvents serves GET /api/1.0/running-sessions/events: a server-sent
// event each time the list differs from the last one sent. The event carries no
// data; the page reads the list again.
//
// The stream ends when stop is done, so it never holds up the daemon's shutdown.
func RunningSessionEvents(
	stop context.Context,
	sessions pkg.RunningSessions,
	interval time.Duration,
) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if !runningSessionsReadable(resp, req) {
			return
		}
		ctx := req.Context()
		// The server's WriteTimeout is a deadline for the whole response and would
		// cut the stream off.
		if err := clearWriteDeadline(ctx, resp); err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		flusher, ok := resp.(http.Flusher)
		if !ok {
			writeError(resp, http.StatusInternalServerError,
				errors.Errorf(ctx, "streaming is not supported"))
			return
		}
		resp.Header().Set("Content-Type", "text/event-stream")
		resp.Header().Set("Cache-Control", "no-cache")
		var last []byte
		emit := func() bool {
			frame := "event: sessions\ndata: {}\n\n"
			if payload := runningSessionsPayload(ctx, sessions); payload == nil || bytes.Equal(payload, last) {
				// A comment line: it keeps a quiet stream open and shows a closed one.
				frame = ": unchanged\n\n"
			} else {
				last = payload
			}
			if _, err := resp.Write([]byte(frame)); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for emit() {
			select {
			case <-stop.Done():
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

// runningSessionsPayload returns the list as JSON, nil when it cannot be read: one
// failed reading must not end the stream.
func runningSessionsPayload(ctx context.Context, sessions pkg.RunningSessions) []byte {
	list, err := sessions.List(ctx)
	if err != nil {
		glog.Warningf("list running sessions for the event stream failed: %v", err)
		return nil
	}
	payload, err := json.Marshal(list)
	if err != nil {
		glog.Warningf("marshal running sessions failed: %v", err)
		return nil
	}
	return payload
}

// runningSessionsReadable answers the request itself and returns false when it is
// not a GET from this machine.
func runningSessionsReadable(resp http.ResponseWriter, req *http.Request) bool {
	if !pkg.LoopbackRequest(req) {
		resp.WriteHeader(http.StatusForbidden)
		return false
	}
	if req.Method != http.MethodGet {
		resp.Header().Set("Allow", http.MethodGet)
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(req.Context(), "method %q not allowed", req.Method))
		return false
	}
	return true
}
