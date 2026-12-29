// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"log"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// This file wires the ported wake decision to the real readers, so `sweepgate` can
// call it without importing this package (the import runs the other way).
type WakeWiring struct {
	// ManagerStateDir / SessionMarkerDir are the two registries the union reads.
	ManagerStateDir  string
	SessionMarkerDir string
	// SessionsDir is Claude Code's registry, for the pids.
	SessionsDir string
	// Vault is the vault root the stand-down read resolves pages under.
	Vault string
	// WeztermBin is the terminal the pane reads and writes go through.
	WeztermBin string
	// GuardTimeout bounds one guard call.
	GuardTimeout time.Duration
}

// NewWakeFunc builds the function `sweepgate` calls on a verdict change.
//
// It returns the ONE line the reference prints, so the sweep gate's log line keeps its
// shape. `vault` decides which vault the subject's page is read from. It never filters the
// manager: the state files carry the old vault name, so a filter would refuse every one.
func NewWakeFunc(w WakeWiring) func(
	ctx context.Context, subject, vault string,
) string {
	guardTimeout := w.GuardTimeout
	if guardTimeout <= 0 {
		guardTimeout = 20 * time.Second
	}
	paneList := NewWeztermPaneList(w.WeztermBin)
	registryRecords := NewRegistryRecords(w.SessionsDir)
	pidTTY := NewPIDTTY()
	sendText := NewPaneSender(w.WeztermBin)
	paneText := NewPaneTextReader(w.WeztermBin)
	paneEscapes := NewPaneEscapesReader(w.WeztermBin)

	return func(ctx context.Context, subject, vault string) string {
		// The page is the subject's own vault's. The daemon's vault only fills in for a
		// caller that names none.
		stateVault := strings.TrimSpace(vault)
		if stateVault == "" {
			stateVault = w.Vault
		}
		liveIDs := func() (map[string]bool, bool) { return LiveSessionIDs(w.SessionsDir) }

		run := RunWake(ctx, subject, "auto",
			itoa(WakeDefaultIntervalMinutes), false, WakeEffects{
				ResolveManager: func(ctx context.Context, subject, tier string) (string, string, *bool) {
					return ResolveManagerSession(
						w.ManagerStateDir, w.SessionMarkerDir, subject, tier, liveIDs)
				},
				ResolvePane: func(ctx context.Context, sessionID string) (string, PaneMiss) {
					return ResolvePane(ctx, sessionID, PaneLookupEffects{
						PaneList:        paneList,
						RegistryRecords: registryRecords,
						PIDTTY:          pidTTY,
						DtachSnapshot: func(ctx context.Context) (DtachSnapshot, bool) {
							snap, err := ReadDtachSnapshot(ctx)
							if err != nil {
								return nil, false
							}
							return snap, true
						},
					})
				},
				IsHeadless: func(ctx context.Context, sessionID string) bool {
					return isHeadlessSession(ctx, registryRecords, pidTTY, sessionID)
				},
				IsBackgroundSession: NewBackgroundSessionReader(w.SessionsDir),
				Guard: func(ctx context.Context, pane, subjectState string) string {
					return runWakeGuard(ctx, guardTimeout, pane, subjectState, paneEscapes)
				},
				ReadState: func(ctx context.Context, subject, branch string) string {
					return wakeSubjectState(ctx, subject, branch, stateVault)
				},
				TypeWake: func(ctx context.Context, pane, prompt string, dryRun bool) string {
					return TypeWake(ctx, pane, prompt, dryRun, WakeWriteEffects{
						SendText: sendText,
						PaneText: paneText,
					})
				},
			})
		return run.Line
	}
}

// WakeSubjectAsleep reports whether the wake guard would refuse this subject as
// sleeping. The sweep gate folds it into its digest, so the end of a sleep is a change.
func WakeSubjectAsleep(ctx context.Context, subject, branch, vault string) bool {
	return wakeSubjectState(ctx, subject, branch, vault) == SubjectStateSleeping
}

// wakeSubjectState is the subject's `manager-liveness --state` word, or "" when the
// runner printed none.
//
// One source of truth: the in-process manager-liveness runner, not a second copy of
// its rules. `--state` prints `STATE\tslug\tdetail`.
//
// ⚠️ The subject needs its own `--subject` flag. Passed as a bare word after `--state`
// the runner refused every call with a usage error on stderr and an empty stdout, which
// this read as "no state" — so the guard never saw a stopped or a sleeping subject.
func wakeSubjectState(ctx context.Context, subject, branch, vault string) string {
	var out, errOut bytes.Buffer
	code := managerliveness.NewRunner(&out, &errOut,
		managerliveness.WithWorkers(NewEnvLiveWorkerLister())).Run(ctx,
		[]string{"--state", "--subject", subject, "--branch", branch, "--vault", vault})
	line := strings.TrimSpace(out.String())
	if line == "" {
		log.Printf("wake: state of %s %q unread (exit %d): %s",
			branch, subject, code, strings.TrimSpace(errOut.String()))
		return ""
	}
	return strings.SplitN(line, "\t", 2)[0]
}

// isHeadlessSession reports a session whose pids hold no terminal at all.
//
// ⚠️ A live headless manager has no pane BY CONSTRUCTION, so the wake names it HEADLESS
// rather than NO-PANE — measured 2026-11-15, every wake on a headless `--resume`
// manager was lost under NO-PANE.
func isHeadlessSession(
	ctx context.Context,
	records func(context.Context, string) []int,
	pidTTY func(context.Context, int) (string, bool),
	sessionID string,
) bool {
	pids := records(ctx, sessionID)
	if len(pids) == 0 {
		return false
	}
	for _, pid := range pids {
		if tty, known := pidTTY(ctx, pid); known && tty != "" {
			return false
		}
	}
	return true
}

// Ported from `scripts/pane-wake-guard.py`: the pane's verdict line.
//
// Any failure is a SKIP, never a wake: a guard that could not answer must not licence
// typing into a live pane.
//
// ⚠️ **The verdict is in-process — the exec path is gone.** The Python guard
// (`scripts/pane-wake-guard.py`, `--pane-id … --allow-machine-wait`) was deleted
// 2026-12-18: the `GuardScript` config field it hung off is removed, and its last other
// consumer (`scripts/transport-read-check.py`'s `pwg` entries) was retired with it.
// `script` is retained in the signature and deliberately unused.
//
// `allowMachineWait` is true because the Python call always passed
// `--allow-machine-wait`, and `blockedReason` is empty because it never passed
// `--blocked-reason` — preserving both keeps the verdict identical.
//
// `readPane` is injected so a test can drive the read → verdict → string path without a
// terminal; production passes `NewPaneEscapesReader(w.WeztermBin)`.
func runWakeGuard(
	ctx context.Context,
	timeout time.Duration,
	pane, subjectState string,
	readPane func(context.Context, string) *string,
) string {
	guardCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	text := readPane(guardCtx, pane)
	return PaneGuardVerdictWithReason(text, true, subjectState, "")
}
