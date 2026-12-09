// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// This file wires the ported wake decision to the real readers, so `sweepgate` can
// call it without importing this package (the import runs the other way).
type WakeWiring struct {
	// ManagerStateDir / SessionMarkerDir are the two registries the union reads.
	ManagerStateDir  string
	SessionMarkerDir string
	// SessionsDir is Claude Code's registry, for the pids.
	SessionsDir string
	// Liveness is the classifier's config for the stand-down read.
	Liveness CheckConfig
	// Now supplies the clock.
	Now libtime.CurrentDateTimeGetter
	// WeztermBin is the terminal the pane reads and writes go through.
	WeztermBin string
	// GuardScript is `pane-wake-guard.py`, still exec'd — it is its own port.
	GuardScript string
	// GuardTimeout bounds one guard call.
	GuardTimeout time.Duration
}

// NewWakeFunc builds the function `sweepgate` calls on a verdict change.
//
// It returns the ONE line the reference prints, so the sweep gate's log line keeps its
// shape. `vault` is carried for context only, exactly as the reference does: the state
// files carry the old vault name, so a vault filter would refuse every manager.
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

	return func(ctx context.Context, subject, vault string) string {
		_ = vault
		liveIDs := func() (map[string]bool, bool) { return LiveSessionIDs(w.SessionsDir) }

		run := RunWake(ctx, subject, "auto",
			itoa(WakeDefaultIntervalMinutes), false, WakeEffects{
				ResolveManager: func(ctx context.Context, subject, tier string) (string, string, *bool) {
					return ResolveManagerSession(
						w.ManagerStateDir, w.SessionMarkerDir, subject, tier, liveIDs)
				},
				ResolvePane: func(ctx context.Context, sessionID string) (string, string) {
					return ResolvePane(ctx, sessionID, PaneLookupEffects{
						PaneList:        paneList,
						RegistryRecords: registryRecords,
						PIDTTY:          pidTTY,
					})
				},
				IsHeadless: func(ctx context.Context, sessionID string) bool {
					return isHeadlessSession(ctx, registryRecords, pidTTY, sessionID)
				},
				Guard: func(ctx context.Context, pane, subjectState string) string {
					return runWakeGuard(ctx, w.GuardScript, guardTimeout, pane, subjectState)
				},
				ReadState: func(ctx context.Context, subject, branch string) string {
					cfg := ClassifyConfig{
						StateDir:         w.Liveness.StateDir,
						GateLoopStateDir: w.Liveness.GateLoopStateDir,
						ProjectsDir:      w.Liveness.ProjectsDir,
						Now:              time.Time(w.Now.Now()),
						Registry:         w.Liveness.Registry,
					}
					state, _ := Classify(cfg, branch+"--"+BaseSlug(subject))
					return string(state)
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

// runWakeGuard is `pane-wake-guard.py`'s verdict line for the pane.
//
// Any failure is a SKIP, never a wake: a guard that could not answer must not licence
// typing into a live pane.
func runWakeGuard(
	ctx context.Context,
	script string,
	timeout time.Duration,
	pane, subjectState string,
) string {
	guardCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"--pane-id", pane, "--allow-machine-wait"}
	if subjectState != "" {
		args = append(args, "--subject-state", subjectState)
	}
	out, _, code, err := runScript(guardCtx, PythonBin,
		append([]string{expandedDir(script)}, args...)...)
	if err != nil {
		return "error:" + err.Error()
	}
	if code != 0 && strings.TrimSpace(out) == "" {
		return "error:no-verdict"
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return "error:no-verdict"
	}
	return strings.TrimSpace(lines[0])
}
