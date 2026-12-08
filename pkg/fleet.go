// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"

	"github.com/bborbe/errors"
)

// skipReason says why a live session was not delivered to. The empty value means
// the session is eligible for delivery.
type skipReason string

const (
	// skipNone means the session may be delivered to.
	skipNone skipReason = ""
	// skipBusy means the session is mid-turn or parked on a gate. Nothing is ever
	// typed or written into it: a delivery would cut the turn or answer the gate.
	// A headless child the supervisor holds gets the command queued in its inbox
	// instead — see queueBusy.
	skipBusy skipReason = "busy"
	// skipNoPane means the session is a shell, not a Claude session, so it has no
	// command surface.
	skipNoPane skipReason = "no-pane"
	// skipUnreadable means the session's status could not be read, so nothing is
	// typed into it.
	skipUnreadable skipReason = "status-unreadable"
)

// fleetSession is one live session plus the decision taken about it before any
// delivery.
type fleetSession struct {
	Entry  RegistryEntry
	Skip   skipReason
	Detail string
}

// liveSessions enumerates every live session, scoped to `only` when non-empty,
// and decides per session whether a fleet-wide slash command may be typed into
// it. It is the single enumeration both fleet verbs share, so a session the
// reload skips is skipped by the fleet command for the same reason.
func liveSessions(
	ctx context.Context,
	deps ReloadFleetDeps,
	only []string,
) ([]fleetSession, error) {
	live, err := deps.Registry.Live(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list live sessions failed")
	}
	onlySet := toSet(only)
	sessions := make([]fleetSession, 0, len(live))
	for _, entry := range live {
		// A fleet run types into panes, so it can outlast the caller's interest:
		// stop enumerating rather than delivering to a fleet nobody is waiting on.
		select {
		case <-ctx.Done():
			return nil, errors.Wrapf(ctx, ctx.Err(), "fleet enumeration cancelled")
		default:
		}
		if len(onlySet) > 0 {
			if _, ok := onlySet[entry.SessionID]; !ok {
				continue
			}
		}
		sessions = append(sessions, decideSession(ctx, deps, entry))
	}
	return sessions, nil
}

// decideSession reads one session's status and records why it must be skipped.
// A nil status means the session is unlisted; delivery decides that one.
func decideSession(
	ctx context.Context,
	deps ReloadFleetDeps,
	entry RegistryEntry,
) fleetSession {
	session := fleetSession{Entry: entry}
	status, err := deps.Registry.Status(ctx, entry.SessionID)
	if err != nil {
		session.Skip = skipUnreadable
		session.Detail = "status read failed: " + err.Error()
		return session
	}
	if status == nil {
		return session
	}
	switch *status {
	case "busy", "waiting":
		session.Skip = skipBusy
		session.Detail = "status " + *status
	case "shell":
		session.Skip = skipNoPane
		session.Detail = "shell session"
	}
	return session
}

// queueBusy records command in the inbox of a busy session the supervisor holds,
// and returns the item id, or "" with the detail the `busy` outcome should carry.
//
// It is the one place the two fleet verbs turn "busy" into "queued", and it sits
// before any transport is chosen on purpose. Only the supervisor can say whether
// a session is one of its children, and it says so by refusing an id it does not
// hold — so a busy TAB session falls through here with nothing typed into any
// pane, exactly as before. Measured 2026-12-08: a fleet reload reported `busy`
// for 21 of 32 sessions, 16 of them headless children this path now reaches.
func queueBusy(
	ctx context.Context,
	deps ReloadFleetDeps,
	session fleetSession,
	command string,
) (itemID string, detail string) {
	if deps.Inbox == nil {
		return "", session.Detail
	}
	item, deduplicated, err := deps.Inbox.Enqueue(
		ctx, session.Entry.SessionID, InboxRequest{Text: command},
	)
	switch {
	case err == nil && deduplicated:
		return item.ID, fmt.Sprintf("inbox item %s already pending (%s)", item.ID, session.Detail)
	case err == nil && item.State != AcceptedInboxItemState:
		// The registry said busy but the supervisor saw a turn boundary and wrote the
		// item at once. The registry lags the child's own stream, so the outcome
		// stays `queued` — nothing observed the command run — and the detail says
		// what actually happened.
		return item.ID, fmt.Sprintf("inbox item %s %s at once (%s)", item.ID, item.State, session.Detail)
	case err == nil:
		return item.ID, fmt.Sprintf("inbox item %s (%s)", item.ID, session.Detail)
	case errors.Is(err, ErrSessionNotFound):
		return "", session.Detail
	default:
		return "", fmt.Sprintf("%s; inbox refused: %v", session.Detail, err)
	}
}
