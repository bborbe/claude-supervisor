// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// ResumeHold reports whether a session id is held, and the hold's reason.
//
// It is the durable mark a hand-resume writes before exec (`session-holds hold
// <sid>`): the hold outlives the interactive process, so the wrapper still sees
// it after the operator's tab exits — the window a process-table scan cannot
// cover, because the interactive process was already gone when the wrapper
// spawned its competing headless child.
type ResumeHold func(ctx context.Context, sessionID string) (HoldState, string)

// NewResumeHold builds the resume hold check over the Go hold store.
//
// The tri-state is kept, not collapsed: HoldHeld refuses with the hold's own
// reason in the log line, HoldUnknown (an unreadable store or pane list) refuses
// too — a broken read must never license a resume. The source is
// `~/.claude/state/session-holds.json` (override `SUPERVISOR_SESSION_HOLDS`),
// the same store `session-holds` writes and the keepalive hold reads.
func NewResumeHold(deps sessionholds.Deps) ResumeHold {
	return func(ctx context.Context, sessionID string) (HoldState, string) {
		if sessionID == "" {
			return HoldNotHeld, ""
		}
		verdict, reason := sessionholds.State(ctx, deps, sessionID)
		switch verdict {
		case sessionholds.Held:
			return HoldHeld, reason
		case sessionholds.Unknown:
			return HoldUnknown, reason
		default:
			return HoldNotHeld, ""
		}
	}
}
