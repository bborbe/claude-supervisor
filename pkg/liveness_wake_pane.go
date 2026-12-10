// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"
)

// This file ports `manager-wake.py`'s pane lookup: `find_pane` and `resolve_pane`.
//
// ⚠️ **The join runs FROM the target session** — registry record → pid → tty → the
// pane with that `tty_name` — rather than through a `{tty: session}` map, which is
// last-write-wins: any second registered session on the manager's tty made the
// manager's pane resolve to that other session and the wake read NO-PANE.
const (
	// PaneMissWeztermUnreadable is the pane list failing.
	PaneMissWeztermUnreadable = "wezterm-unreadable"
	// PaneMissNoRegistryEntry is no registry record carrying the id.
	PaneMissNoRegistryEntry = "no-registry-entry"
	// PaneMissTTYUnreadable is `ps` failing for every pid.
	PaneMissTTYUnreadable = "tty-unreadable"
	// PaneMissNoTTY is the pid holding no terminal.
	PaneMissNoTTY = "no-tty"
	// PaneMissTTYNotAPanePrefix prefixes a tty that matches no WezTerm pane.
	PaneMissTTYNotAPanePrefix = "tty-not-a-pane:"
	// PaneAttempts is how many times a TRANSIENT miss is retried before the tick gives
	// the wake up.
	//
	// ⚠️ Measured 2026-11-16: over 24 h the gate logged 20 NO-PANE results, every one
	// `reason=wezterm-unreadable`, while wakes minutes either side succeeded — so the
	// read fails per call, flakily, and one retry was not enough. Four attempts span
	// ~6 s inside a tick that already takes seconds.
	PaneAttempts = 4
	// PaneRetryDelay is the pause between transient attempts.
	PaneRetryDelay = 2 * time.Second
)

// paneTransientMisses are the reasons a second read may not repeat; anything else is a
// standing fact about the session and is reported on the first read.
var paneTransientMisses = map[string]bool{
	PaneMissWeztermUnreadable: true,
	PaneMissTTYUnreadable:     true,
}

// PaneInfo is one WezTerm pane.
type PaneInfo struct {
	// PaneID is the pane's id.
	PaneID string
	// TTYName is the pane's `tty_name`, e.g. `/dev/ttys004`.
	TTYName string
}

// PaneLookupEffects are the pane lookup's reads, injected.
type PaneLookupEffects struct {
	// PaneList returns every pane, or nil when the read failed.
	PaneList func(ctx context.Context) []PaneInfo
	// RegistryRecords returns the pids registered for the session.
	RegistryRecords func(ctx context.Context, sessionID string) []int
	// PIDTTY returns the tty a pid holds. `known` false means the read failed; an empty
	// tty with known true means the process holds no terminal.
	PIDTTY func(ctx context.Context, pid int) (tty string, known bool)
	// Sleep pauses between transient attempts. Nil uses PaneRetryDelay.
	Sleep func(ctx context.Context, d time.Duration)
}

// FindPane answers the pane whose tty the session's own pid holds.
func FindPane(ctx context.Context, sessionID string, fx PaneLookupEffects) (string, string) {
	panes := fx.PaneList(ctx)
	if panes == nil {
		return "", PaneMissWeztermUnreadable
	}
	pids := fx.RegistryRecords(ctx, sessionID)
	if len(pids) == 0 {
		return "", PaneMissNoRegistryEntry
	}
	ttys := []string{}
	unreadable := 0
	for _, pid := range pids {
		tty, known := fx.PIDTTY(ctx, pid)
		switch {
		case !known:
			unreadable++
		case tty != "":
			ttys = append(ttys, tty)
		}
	}
	if len(ttys) == 0 {
		if unreadable == len(pids) {
			return "", PaneMissTTYUnreadable
		}
		return "", PaneMissNoTTY
	}
	for _, pane := range panes {
		// The pane's tty carries the `/dev/` prefix; `ps` reports the bare name.
		bare := strings.Replace(pane.TTYName, "/dev/", "", 1)
		for _, tty := range ttys {
			if tty == bare {
				return pane.PaneID, ""
			}
		}
	}
	return "", PaneMissTTYNotAPanePrefix + ttys[0]
}

// ResolvePane is FindPane, retried on a transient miss.
//
// ⚠️ Measured 2026-11-14 17:26–17:32Z: four live managers, each heartbeating in its own
// pane throughout, all read NO-PANE in one six-minute window and resolved again
// afterwards. The reason is carried on the result line so that window is diagnosable,
// and a transient read is retried before the tick gives the wake up.
func ResolvePane(ctx context.Context, sessionID string, fx PaneLookupEffects) (string, string) {
	sleep := fx.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	pane, reason := FindPane(ctx, sessionID, fx)
	for attempt := 1; attempt < PaneAttempts; attempt++ {
		if pane != "" || !paneTransientMisses[reason] {
			break
		}
		sleep(ctx, PaneRetryDelay)
		pane, reason = FindPane(ctx, sessionID, fx)
	}
	return pane, reason
}
