// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"

	"github.com/bborbe/errors"
)

// ManagerDriver drives one waiting manager and returns the result as its JSON
// document.
//
// It is an interface here for the reason ManagerCensus is: the driver lives in
// pkg/managerfleet, which imports this package. `POST /api/1.0/managers/drive`
// serves the same value, so the two faces answer with the same bytes. The
// contract is docs/manager-census.md § The unblock drive.
type ManagerDriver interface {
	// Serve takes a `{"session_id": "…"}` body. A malformed one wraps
	// ErrInvalidManagerRequest, before anything is typed.
	Serve(ctx context.Context, body []byte) ([]byte, error)
}

// managerDrive is the MCP half of the one drive.
//
// A nil driver is a daemon wiring slip, refused by name.
func (s *RosterToolServer) managerDrive(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	if s.Drive == nil {
		return "", errors.Errorf(ctx, "manager_drive is not wired")
	}
	out, err := s.Drive.Serve(ctx, args)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "manager_drive failed")
	}
	return string(out), nil
}

// managerDriveToolDefinition describes the manager_drive tool.
func managerDriveToolDefinition() any {
	return toolDef(ToolManagerDrive,
		"Type the daemon's configured unblock line into ONE waiting manager's pane, once per "+
			"state. Only a WAIT-OPERATOR or WAIT-EXTERNAL manager is driven, and only when "+
			"its current state_key was not driven before; the pane guard must read its pane "+
			"as idle. Returns `result`: `delivered`, a `skip:` token (`not-wait-bucket`, "+
			"`already-driven`, `no-pane`, or the pane guard's verdict) or a `refused:` token "+
			"(`unknown-session`, `unresolved`, `other-family`, `drive-ledger-unreadable`, "+
			"`pane-join-failed`, `subject-state-unreadable`, `unverified-send`). The line "+
			"typed is the daemon's configuration and cannot be passed. Same JSON as "+
			"`POST /api/1.0/managers/drive`.",
		map[string]any{
			"session_id": stringProp("the manager's session id, as manager_census lists it"),
		},
		"session_id")
}
