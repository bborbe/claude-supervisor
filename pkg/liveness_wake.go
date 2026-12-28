// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strconv"
)

// This file ports `manager-wake.py`'s decision: `main()`'s branch table.
//
// The wake resolves the subject's manager, finds its pane, runs the hold guard, and
// types the round prompt. It is the sweep gate's sole way to wake a manager, so every
// branch prints exactly ONE line and the line names which session it resolved and
// whether it was alive — a `NO-PANE` on a live manager and one on a dead registration
// are different defects.
const (
	// WakeValidBranches are the branches a wake may drive.
	WakeValidBranchesGoal  = "goal"
	WakeValidBranchesTopic = "topic"
	WakeValidBranchesFleet = "fleet"
	// WakeDefaultIntervalMinutes is the round interval when none is given.
	WakeDefaultIntervalMinutes = 15
	// WakeMaxIntervalMinutes bounds the interval, because it is interpolated into the
	// typed prompt: an arbitrary string must not reach a live pane.
	WakeMaxIntervalMinutes = 1440
	// WakeUsageExit is what an invalid interval returns.
	WakeUsageExit = 2
)

// WakeEffects are the wake's side effects, injected.
type WakeEffects struct {
	// ResolveManager is the NEWEST live session among the subject's registrations.
	// `live` is nil when the registry could not be read — liveness unknown, so the wake
	// proceeds on recency and the pane lookup is the gate.
	ResolveManager func(ctx context.Context, subject, tier string) (sessionID, branch string, live *bool)
	// ResolvePane returns the pane id, or the reason the lookup missed.
	ResolvePane func(ctx context.Context, sessionID string) (pane string, miss PaneMiss)
	// IsHeadless reports a live manager with no tty, which has no pane BY CONSTRUCTION.
	IsHeadless func(ctx context.Context, sessionID string) bool
	// IsBackgroundSession reports a live manager whose session registry record carries
	// `kind: bg` — a Claude Code background session. Its tty is the harness's
	// bg-pty-host pty, not a WezTerm pane, so the pane wake can never reach it. Nil
	// means the check is off.
	IsBackgroundSession func(ctx context.Context, sessionID string) bool
	// Guard is the hold check. It returns a verdict starting `wake` when the wake may
	// proceed; anything else is a skip reason.
	Guard func(ctx context.Context, pane, subjectState string) string
	// ReadState is the subject's stand-down/sleep state.
	ReadState func(ctx context.Context, subject, branch string) string
	// TypeWake writes the prompt into the pane and returns the result word.
	TypeWake func(ctx context.Context, pane, prompt string, dryRun bool) string
}

// WakeRun is one wake's answer: the single line and the exit code.
type WakeRun struct {
	// Line is the whole output.
	Line string
	// ExitCode is 2 for a usage error and 0 for every resolved branch — a NO-MANAGER,
	// NO-PANE or SKIP is a normal answer, not a failure.
	ExitCode int
}

// RunWake resolves, guards and types one wake.
func RunWake(
	ctx context.Context,
	subject, tier, interval string,
	dryRun bool,
	fx WakeEffects,
) WakeRun {
	// ⚠️ Validated rather than passed through: the interval is interpolated into the
	// typed prompt, so an arbitrary string must never reach a live pane.
	minutes, convErr := strconv.Atoi(interval)
	if convErr != nil || minutes < 1 || minutes > WakeMaxIntervalMinutes {
		return WakeRun{
			Line: fmt.Sprintf(
				"USAGE: --interval must be an integer 1..%d minutes, got %q",
				WakeMaxIntervalMinutes, interval),
			ExitCode: WakeUsageExit,
		}
	}

	sessionID, branch, live := fx.ResolveManager(ctx, subject, tier)
	if sessionID == "" {
		return WakeRun{Line: fmt.Sprintf(
			"NO-MANAGER subject=%q tier=%s session=- live=no", subject, tier)}
	}
	tail := fmt.Sprintf("session=%s live=%s", cutRunes(sessionID, 8), liveWord(live))

	if live != nil && !*live {
		// Registrations exist, but every one names a dead session: there is no manager
		// to wake, and saying NO-PANE would blame the pane lookup for a missing manager.
		return WakeRun{Line: fmt.Sprintf("NO-MANAGER subject=%q tier=%s %s", subject, tier, tail)}
	}
	switch branch {
	case WakeValidBranchesGoal, WakeValidBranchesTopic, WakeValidBranchesFleet:
	default:
		return WakeRun{Line: fmt.Sprintf(
			"NO-MANAGER subject=%q (unexpected branch %q) %s", subject, branch, tail)}
	}

	pane, miss := fx.ResolvePane(ctx, sessionID)
	if pane == "" {
		alive := live != nil && *live
		if alive && fx.IsHeadless != nil && fx.IsHeadless(ctx, sessionID) {
			// A live manager running headless has no pane BY CONSTRUCTION, so no wake can
			// ever reach it. Named apart from NO-PANE, which is a lookup that missed a
			// session that HAS one — measured 2026-11-15, every wake on a headless
			// `--resume` manager was lost under NO-PANE.
			return WakeRun{Line: fmt.Sprintf("HEADLESS subject=%q %s", subject, tail)}
		}
		if alive && fx.IsBackgroundSession != nil && fx.IsBackgroundSession(ctx, sessionID) {
			// A live manager running as a Claude Code background (`bg`) session holds a
			// pty from the harness's bg-pty-host, not a WezTerm pane, so the pane wake
			// can never reach it. Refused by name rather than left as a NO-PANE lookup
			// miss: the fix is to open the manager in a tab, not to retry the pane join.
			return WakeRun{Line: fmt.Sprintf(
				"REFUSED reason=bg-session subject=%q %s", subject, tail)}
		}
		return WakeRun{Line: fmt.Sprintf(
			"NO-PANE reason=%s subject=%q %s", miss, subject, tail)}
	}

	verdict := fx.Guard(ctx, pane, fx.ReadState(ctx, subject, branch))
	if len(verdict) < 4 || verdict[:4] != "wake" {
		return WakeRun{Line: fmt.Sprintf("SKIP %s pane=%s %s", verdict, pane, tail)}
	}

	prompt := fmt.Sprintf("/supervisor:%s-drive --interval %dm", branch, minutes)
	return WakeRun{Line: fmt.Sprintf("%s %s", fx.TypeWake(ctx, pane, prompt, dryRun), tail)}
}

// liveWord renders the `live=` field: yes / no / unknown.
func liveWord(live *bool) string {
	switch {
	case live == nil:
		return "unknown"
	case *live:
		return "yes"
	default:
		return "no"
	}
}
