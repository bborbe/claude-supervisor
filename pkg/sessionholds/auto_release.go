// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionholds

import (
	"context"
	"os"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// HoldDecision is the classifier's auto-release verdict for one held session.
type HoldDecision struct {
	// Release reports whether the hold may be removed automatically.
	Release bool
	// Reason names the cause when Release is true; empty when kept.
	Reason string
}

// Released is one hold the auto-release sweep removed.
type Released struct {
	// SessionID is the held session the sweep released.
	SessionID string
	// Reason names the cause the classifier returned for the release.
	Reason string
}

// IsTerminalTaskStatus reports whether a task status authorizes releasing its
// session's hold automatically: only `completed` and `aborted` are terminal for
// this sweep. Every other status — including `hold`, `backlog`, `next`, `todo`
// and `in_progress` — keeps the hold.
func IsTerminalTaskStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "aborted":
		return true
	default:
		return false
	}
}

// ClassifyHold decides whether the hold on sessionID may be auto-released.
//
// The rules are ordered and fail closed:
//
//  1. The session's anchored task is terminal (`completed` or `aborted`) →
//     release, reason `auto-release: task <status>`.
//  2. The session is gone from the live registry → release, reason
//     `auto-release: session gone from registry`.
//  3. Otherwise keep — an open task, a task that cannot be found or whose status
//     is empty, or a registry that could not be read (live == nil).
//
// A nil live map means the registry read FAILED rather than answered empty, so
// rule 2 does not fire and an unknown-session hold is kept.
func ClassifyHold(
	sessionID string,
	live map[string]bool,
	taskStatus map[string]string,
) HoldDecision {
	if sessionID == "" {
		return HoldDecision{}
	}
	status := strings.ToLower(strings.TrimSpace(taskStatus[sessionID]))
	if IsTerminalTaskStatus(status) {
		return HoldDecision{
			Release: true,
			Reason:  "auto-release: task " + status,
		}
	}
	if live != nil && !live[sessionID] {
		return HoldDecision{
			Release: true,
			Reason:  "auto-release: session gone from registry",
		}
	}
	return HoldDecision{}
}

// AutoRelease reads the hold store once under its lock, asks decision about
// every held session, removes only the holds the decision releases, writes the
// store back when anything changed, and returns what was released with the
// decision's reason.
//
// The sweep re-reads the store inside the lock, so it never acts on a stale
// snapshot and never drops a hold added after the read. A nil decision is an
// error; a store write failure returns an error and no released list (the
// on-disk store is unchanged because writeStore is atomic).
func AutoRelease(
	ctx context.Context,
	deps Deps,
	decision func(sessionID string) (release bool, reason string),
) ([]Released, error) {
	if decision == nil {
		return nil, errors.New(ctx, "session-holds auto-release has no decision")
	}
	deps = deps.resolved()
	var released []Released
	err := withLock(ctx, deps, func() error {
		doc := readStore(deps)
		holds := holdsOf(doc)
		if len(holds) == 0 {
			return nil
		}
		ordered := make([]string, 0, len(holds))
		for sid := range holds {
			ordered = append(ordered, sid)
		}
		sort.Strings(ordered)
		for _, sid := range ordered {
			if sid == "" {
				continue
			}
			release, reason := decision(sid)
			if !release {
				continue
			}
			delete(holds, sid)
			released = append(released, Released{SessionID: sid, Reason: reason})
		}
		if len(released) == 0 {
			return nil
		}
		doc["holds"] = holds
		return writeStore(deps, doc)
	})
	if err != nil {
		return nil, errors.Wrap(ctx, err, "auto-release session holds failed")
	}
	return released, nil
}

// LiveSessions returns the session ids the registry currently holds.
//
// A registry directory that does not exist is an ERROR, not an empty set: the
// auto-release sweep must fail closed when the registry cannot be read rather
// than treat every hold as a gone session and release the whole store.
func LiveSessions(ctx context.Context, deps Deps) (map[string]bool, error) {
	deps = deps.resolved()
	info, err := os.Stat(deps.RegistryDir)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read session registry %s failed", deps.RegistryDir)
	}
	if !info.IsDir() {
		return nil, errors.Errorf(ctx, "session registry %s is not a directory", deps.RegistryDir)
	}
	return deps.LiveSessions(ctx)
}
