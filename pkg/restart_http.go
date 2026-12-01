// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
)

// Restarter serves one restart_session call over the HTTP route.
//
// It exists so the daemon's own callers — the one-shot CLI and
// `scripts/fleet-keeper.py` — reach the same guards, the same ledger write and
// the same caps the MCP tool does, instead of the shell path this verb replaces.
type Restarter interface {
	// RestartSession runs one restart and returns the reply the MCP tool serves.
	//
	// An empty caller is legal: the daemon's own tick has no session header, and
	// the ledger write still names the session it restarts.
	RestartSession(ctx context.Context, args json.RawMessage) ([]byte, error)
}

// RestartSession implements Restarter.
func (s *RosterToolServer) RestartSession(
	ctx context.Context,
	args json.RawMessage,
) ([]byte, error) {
	out, err := s.restartSession(ctx, args, "")
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}
