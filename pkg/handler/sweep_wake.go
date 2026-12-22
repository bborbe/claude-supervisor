// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// SweepWake wakes ONE subject's manager on demand.
//
// It is the Go wake the sweep-gate-notify job calls instead of exec'ing the
// deleted `scripts/manager-wake.py` script: the daemon already carries the wake
// wiring (`sweepgate.Config.Wake` → `pkg.NewWakeFunc` → `pkg.RunWake`, the Go
// port of the wake decision), so the job asks the daemon to run it and records
// the wake's own one-line result in its ledger's wake column.
//
// POST only, with JSON `{"subject": "<name>", "vault": "<path, optional>"}`. It
// shares the fleet routes' gate — loopback-only, JSON, a bounded body, and no
// write deadline, because a pane wake can outlast the server's 60 s WriteTimeout.
//
// Every outcome of a well-formed request is a 200 with `{"line": "…"}` — the
// wake's own line (`WOKEN pane=… session=… live=yes`, `SKIP skip:…`,
// `NO-PANE …`, `NO-MANAGER …`, …), empty when the wake returned nothing. A
// malformed request is a 400; a daemon with no wake configured (a one-shot
// mode, or a flag set without a vault) is a 503 — never a silent empty 200,
// which a caller would record as a wake that returned nothing.
func SweepWake(base sweepgate.Config) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		body, ok := prepareFleetRequest(ctx, resp, req)
		if !ok {
			return
		}
		var request struct {
			Subject string `json:"subject"`
			Vault   string `json:"vault"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			writeError(resp, http.StatusBadRequest,
				errors.Wrapf(ctx, err, "decode body failed"))
			return
		}
		subject := strings.TrimSpace(request.Subject)
		if subject == "" {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "field %q is required", "subject"))
			return
		}
		if err := sweepgate.RefuseUnsafeSubject(ctx, subject); err != nil {
			writeError(resp, http.StatusBadRequest, err)
			return
		}
		cfg, err := base.WithDefaults(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		if cfg.Wake == nil {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "no wake is configured on this daemon"))
			return
		}
		cfg.Subject = subject
		// The daemon's own vault is the wake's vault (the wake wiring is bound to
		// `-sweep-gate-vault`); a caller's vault only fills an unset config.
		if cfg.Vault == "" {
			cfg.Vault = strings.TrimSpace(request.Vault)
		}
		line := sweepgate.Wake(ctx, cfg, log.Printf)
		payload, err := json.Marshal(struct {
			Line string `json:"line"`
		}{Line: line})
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		if _, err := resp.Write(payload); err != nil { //nolint:gosec // served as application/json, not HTML
			_ = err // the client went away; nothing useful to do with it
		}
	})
}
