// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// PageStopper serves one stop request body and answers with the result JSON.
type PageStopper interface {
	// Serve takes a `{"vault": "…", "kind": "task|goal|topic", "name": "…"}`
	// body. A malformed one wraps pkg.ErrInvalidStopRequest, before anything is
	// written.
	Serve(ctx context.Context, body []byte) ([]byte, error)
}

// Stop serves the operator's Stop click: it clears one task, goal or topic page's
// `running` field and closes its recorded session. The flag is untouched.
//
// POST only, with `{"vault": "<vault>", "kind": "task|goal|topic", "name":
// "<page title>"}`. It shares the fleet routes' gate — loopback-only, JSON, a
// bounded body, and no write deadline, because the close waits for the session's
// pid to leave and can outlast the server's 60 s WriteTimeout.
//
// Every outcome of a well-formed request that gets its turn is a 200 with a
// `result` token: `stopped`, `closed` or a `refused:` token. A malformed body is
// a 400; a request that ends while queued behind a drive, park or stop is a 500.
// The contract is docs/stop-endpoint.md.
func Stop(stopper PageStopper) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		var serve func(ctx context.Context, body []byte) ([]byte, error)
		if stopper != nil {
			serve = stopper.Serve
		}
		serveFleetResult(req.Context(), resp, req, "stop", serve, pkg.ErrInvalidStopRequest)
	})
}
