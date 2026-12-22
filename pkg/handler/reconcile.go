// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// RowReconciler serves one reconcile request body and answers with the result
// JSON.
type RowReconciler interface {
	// Serve takes a `{"vault": "…", "kind": "task|goal|topic", "name": "…",
	// "now": false}` body. A malformed one wraps pkg.ErrInvalidReconcileRequest,
	// before anything is read or written.
	Serve(ctx context.Context, body []byte) ([]byte, error)
}

// Reconcile serves the card's session toggle nudge: it reads one row's wanted
// state from its page, compares it with the row's actual session state and
// closes, opens or leaves the row alone through the shared reconcile decision.
//
// POST only, with `{"vault": "<vault>", "kind": "task|goal|topic", "name":
// "<page title>", "now": false}` — the optional one-shot `now` flag
// force-closes the row's session mid-turn when the decision is close. It shares
// the fleet routes' gate — loopback-only, JSON, a bounded body, and no write
// deadline, because an open or a close can outlast the server's 60 s
// WriteTimeout.
//
// Every outcome of a well-formed request is a 200 with a `result` token:
// `opened`, `closed`, `noop` or a `refused:` token. A malformed body is a 400.
// The contract is docs/reconcile-endpoint.md.
func Reconcile(reconciler RowReconciler) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		var serve func(ctx context.Context, body []byte) ([]byte, error)
		if reconciler != nil {
			serve = reconciler.Serve
		}
		serveFleetResult(
			req.Context(), resp, req, "reconcile", serve, pkg.ErrInvalidReconcileRequest,
		)
	})
}
