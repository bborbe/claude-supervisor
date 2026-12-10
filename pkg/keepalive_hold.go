// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// HoldState is the three-state answer to "is this session held".
//
// ⚠️ **It is a tri-state, not a bool.** SC2 requires the tick to report `skipped
// reason=hold` for a HELD session and `skipped reason=hold-unknown` for one whose
// heldness could not be read; a bool would collapse the two and fail SC2's second
// fixture. Both states skip the act, but the reason distinguishes them so an
// unreadable hold store is visible rather than reported as a clean hold.
type HoldState int

const (
	// HoldNotHeld — the session may be acted on.
	HoldNotHeld HoldState = iota
	// HoldHeld — the session is held; skip with `reason=hold`.
	HoldHeld
	// HoldUnknown — heldness could not be read; skip with `reason=hold-unknown`.
	HoldUnknown
)

// KeepaliveHold reports whether a session is held, and why it could not be told.
type KeepaliveHold func(ctx context.Context, sessionID string) (HoldState, error)

// NewKeepaliveHold builds the hold check over the Go hold store.
//
// ⚠️ **Three states, not two.** A store entry or a Hold-window pane is HoldHeld;
// an UNREADABLE pane list is HoldUnknown — the tick skips, but reports
// `reason=hold-unknown`, not `hold`, so an unreadable transport is distinguishable
// from a real hold. A missing or malformed role map is the documented fallback to
// explicit holds only and answers HoldNotHeld.
//
// The source is `~/.claude/state/session-holds.json` (override
// `SUPERVISOR_SESSION_HOLDS`), read in-process — the script that used to answer
// this is deleted.
//
// The fixed order at each call site is hold → claim → act: a held (or unknown)
// session is skipped before the claim is taken, so the claim is not spent on a
// session the tick must leave alone.
func NewKeepaliveHold(deps sessionholds.Deps) KeepaliveHold {
	return func(ctx context.Context, sessionID string) (HoldState, error) {
		if sessionID == "" {
			return HoldNotHeld, errors.New(ctx, "keepalive hold needs a session id")
		}
		verdict, _ := sessionholds.State(ctx, deps, sessionID)
		switch verdict {
		case sessionholds.Held:
			return HoldHeld, nil
		case sessionholds.Unknown:
			return HoldUnknown, nil
		default:
			return HoldNotHeld, nil
		}
	}
}
