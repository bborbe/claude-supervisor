// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"

	"github.com/bborbe/errors"
)

// ManagerParker parks one waiting manager and returns the result as its JSON
// document.
//
// It is an interface here for the reason ManagerCensus is: the parker lives in
// pkg/managerfleet, which imports this package. `POST /api/1.0/managers/park`
// serves the same value, so the two faces answer with the same bytes. The
// contract is docs/manager-census.md § The park.
type ManagerParker interface {
	// Serve takes a `{"session_id": "…", "wake": "<RFC3339, optional>"}` body. A
	// malformed one wraps ErrInvalidManagerRequest, before anything is written.
	Serve(ctx context.Context, body []byte) ([]byte, error)
}

// managerPark is the MCP half of the one park.
//
// A nil parker is a daemon wiring slip, refused by name.
func (s *RosterToolServer) managerPark(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	if s.Park == nil {
		return "", errors.Errorf(ctx, "manager_park is not wired")
	}
	out, err := s.Park.Serve(ctx, args)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "manager_park failed")
	}
	return string(out), nil
}

// managerParkToolDefinition describes the manager_park tool.
func managerParkToolDefinition() any {
	return toolDef(ToolManagerPark,
		"Park ONE waiting manager: defer its subject page to a wake instant and close its "+
			"session. Parks only a WAIT-OPERATOR or WAIT-EXTERNAL manager that is not the "+
			"stood-down row, whose current state_key was already driven, with no live or "+
			"parked worker, an idle pane, and a wake at least 60 minutes away. `wake` is "+
			"optional: without it the wake is the earliest date the waits name when every "+
			"wait is dated, else now + 4 h. Returns `result`: `parked`, a `skip:` token "+
			"(`not-wait-bucket`, `deliberate-stop`, `not-driven`, `live-workers`, "+
			"`short-wait`, `no-pane`, or the pane guard's verdict) or a `refused:` token "+
			"(`unknown-session`, `unresolved`, `other-family`, or close-worker.py's own "+
			"reason). A refused close restores the previous defer_date. Same JSON as "+
			"`POST /api/1.0/managers/park`.",
		map[string]any{
			"session_id": stringProp("the manager's session id, as manager_census lists it"),
			"wake":       stringProp("optional RFC3339 instant to defer the subject to"),
		},
		"session_id")
}
