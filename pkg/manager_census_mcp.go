// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// ManagerCensus serves the per-manager lifecycle census as its JSON document.
//
// It is an interface here because the census lives in pkg/managerfleet, which
// imports this package: the roster face names what it needs and the daemon wires
// the implementation in. `GET /api/1.0/managers` serves the same value, so the
// two faces answer with the same bytes. The contract is docs/manager-census.md.
type ManagerCensus interface {
	// Serve returns the census JSON. It reads and never writes.
	Serve(ctx context.Context) ([]byte, error)
}

// managerCensus is the MCP half of the one census.
//
// A nil census is a daemon wiring slip, refused by name.
func (s *RosterToolServer) managerCensus(ctx context.Context) (string, error) {
	if s.Census == nil {
		return "", errors.Errorf(ctx, "manager_census is not wired")
	}
	out, err := s.Census.Serve(ctx)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "manager_census failed")
	}
	return string(out), nil
}

// managerCensusToolDefinition describes the manager_census tool.
func managerCensusToolDefinition() any {
	return toolDef(ToolManagerCensus,
		"List every live goal and topic manager with exactly one lifecycle bucket each: "+
			"WORKING, WAIT-OPERATOR, WAIT-EXTERNAL, READY-CLOSE or UNRESOLVED, plus the "+
			"sentence that explains it and the per-class task counts. Read-only — it wakes, "+
			"closes and writes nothing. Takes no arguments and returns the same JSON as "+
			"`GET /api/1.0/managers`.",
		map[string]any{})
}
