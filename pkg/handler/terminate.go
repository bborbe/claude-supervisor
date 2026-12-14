// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// SessionTerminator serves one terminate request body and answers with the
// result JSON.
type SessionTerminator interface {
	// TerminateSession takes a `{"session_id": "…", "name": "…"}` body and
	// terminates that session. A malformed one wraps
	// pkg.ErrInvalidTerminateRequest, before anything is signalled.
	TerminateSession(ctx context.Context, body []byte) ([]byte, error)
}

// Terminate serves one targeted session termination: the board's take-over
// stops the session it is replacing through this route instead of scanning `ps`
// for the pid and signalling it itself.
//
// POST only, with `{"session_id": "<uuid>", "name": "<tab title>"}`. It shares
// the fleet routes' gate — loopback-only, JSON, a bounded body, and no write
// deadline, because the registry read inside can outlast the server's
// WriteTimeout. The name is a fallback target for a card whose launch has not
// recorded a session id yet; the session id wins whenever the registry lists it.
//
// Every outcome of a well-formed request that gets its turn is a 200 with a
// `result` token: `terminated`, `already-gone` or a `refused:` token. A
// malformed body is a 400.
//
// It is deliberately NOT the /api/1.0/stop route. That one stops a *page*: it
// clears `running`, and its close applies close-worker.py's guards, which refuse
// a mid-turn child and one parked on a gate. A take-over must be able to reach
// exactly those sessions.
//
// The contract is docs/terminate-endpoint.md.
func Terminate(terminator SessionTerminator) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		var serve func(ctx context.Context, body []byte) ([]byte, error)
		if terminator != nil {
			serve = terminator.TerminateSession
		}
		serveFleetResult(req.Context(), resp, req, "terminate", serve,
			pkg.ErrInvalidTerminateRequest)
	})
}
