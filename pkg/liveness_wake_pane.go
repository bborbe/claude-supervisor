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
// PaneMiss is why a pane lookup missed: the closed vocabulary FindPane and
// ResolvePane return beside the pane id.
type PaneMiss string

const (
	// PaneMissWeztermUnreadable is the pane list failing.
	PaneMissWeztermUnreadable PaneMiss = "wezterm-unreadable"
	// PaneMissNoRegistryEntry is no registry record carrying the id.
	PaneMissNoRegistryEntry PaneMiss = "no-registry-entry"
	// PaneMissTTYUnreadable is `ps` failing for every pid.
	PaneMissTTYUnreadable PaneMiss = "tty-unreadable"
	// PaneMissNoTTY is the pid holding no terminal.
	PaneMissNoTTY PaneMiss = "no-tty"
	// PaneMissTTYNotAPanePrefix prefixes a tty that matches no WezTerm pane; the
	// complete miss value is PaneMissTTYNotAPanePrefix + the bare tty name.
	PaneMissTTYNotAPanePrefix PaneMiss = "tty-not-a-pane:"
	// PaneMissDetached is a live dtach-held session with no attach client on any
	// pane tty — a socket with no pane to type into, not a lookup that missed.
	PaneMissDetached PaneMiss = "detached"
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

// AvailablePaneMisses is the closed set of static PaneMiss values; the
// PaneMissTTYNotAPanePrefix family carries a tty suffix.
var AvailablePaneMisses = []PaneMiss{
	PaneMissWeztermUnreadable,
	PaneMissNoRegistryEntry,
	PaneMissTTYUnreadable,
	PaneMissNoTTY,
	PaneMissDetached,
}

// paneTransientMisses are the reasons a second read may not repeat; anything else is a
// standing fact about the session and is reported on the first read.
var paneTransientMisses = map[PaneMiss]bool{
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
	// DtachSnapshot returns the process table the dtach join reads; ok=false when
	// the read failed. Nil means no dtach join (the pre-dtach behaviour).
	DtachSnapshot func(ctx context.Context) (snap DtachSnapshot, ok bool)
	// Sleep pauses between transient attempts. Nil uses PaneRetryDelay.
	Sleep func(ctx context.Context, d time.Duration)
}

// FindPane answers the pane whose tty the session's own pid holds.
//
// Two joins, as in PanesForPIDs: the direct pid → tty → pane join, then the
// dtach join (pid → parent dtach server argv → socket; pane tty → dtach attach
// client argv → socket) for a dtach-wrapped session whose claude runs on the
// dtach server's pty rather than the pane's tty. A live dtach socket with no
// attach client is reported as PaneMissDetached, never as a tty miss.
func FindPane(ctx context.Context, sessionID string, fx PaneLookupEffects) (string, PaneMiss) {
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
	return findDtachPane(ctx, pids, panes, ttys, fx)
}

// findDtachPane resolves the pane through the shared dtach join, and reports a
// detached dtach session with its own reason instead of a tty miss.
func findDtachPane(
	ctx context.Context,
	pids []int,
	panes []PaneInfo,
	ttys []string,
	fx PaneLookupEffects,
) (string, PaneMiss) {
	if fx.DtachSnapshot == nil {
		return "", ttyNotAPaneMiss(ttys[0])
	}
	snap, ok := fx.DtachSnapshot(ctx)
	if !ok {
		return "", PaneMissTTYUnreadable
	}
	panesByID := make(map[string]string, len(panes))
	for _, pane := range panes {
		panesByID[pane.PaneID] = pane.TTYName
	}
	joined := JoinDtachPanes(panesByID, snap, pids)
	for _, pid := range pids {
		if paneID, found := joined[pid]; found {
			return paneID, ""
		}
	}
	for _, pid := range pids {
		if socket := snap.SocketForPID(pid); socket != "" &&
			snap.ClientTTYForSocket(socket) == "" {
			return "", PaneMissDetached
		}
	}
	return "", ttyNotAPaneMiss(ttys[0])
}

// ResolvePane is FindPane, retried on a transient miss.
//
// ⚠️ Measured 2026-11-14 17:26–17:32Z: four live managers, each heartbeating in its own
// pane throughout, all read NO-PANE in one six-minute window and resolved again
// afterwards. The reason is carried on the result line so that window is diagnosable,
// and a transient read is retried before the tick gives the wake up.
func ResolvePane(ctx context.Context, sessionID string, fx PaneLookupEffects) (string, PaneMiss) {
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

// ttyNotAPaneMiss builds the miss value for a tty that matches no WezTerm pane.
func ttyNotAPaneMiss(tty string) PaneMiss {
	return PaneMissTTYNotAPanePrefix + PaneMiss(tty)
}
