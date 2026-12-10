// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Restart serves the one-shot restart route.
//
// POST only, with the restart_session arguments as the body. It shares the fleet
// routes' gate — loopback-only, JSON, a bounded body, no write deadline — and
// writes the restarter's reply verbatim, so the MCP tool and this route cannot
// disagree about a restart. A refusal is the caller's to fix and carries its
// token, so it answers 400; only an internal fault is a 500.
func Restart(restarter pkg.Restarter) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		var serve func(ctx context.Context, body []byte) ([]byte, error)
		if restarter != nil {
			// RestartSession takes the arguments as json.RawMessage; the body
			// already is one, so the closure only names the type.
			serve = func(ctx context.Context, body []byte) ([]byte, error) {
				return restarter.RestartSession(ctx, json.RawMessage(body))
			}
		}
		serveFleetResult(req.Context(), resp, req, "restart", serve, pkg.ErrRestartRefused)
	})
}
