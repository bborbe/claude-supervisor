// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
)

// closeExitDeadline bounds the wait for a signalled pid to disappear. Claude Code
// deletes the registry entry on exit, so this is normally a fraction of a second;
// the bound exists so a hung exit is REPORTED rather than waited on forever.
const closeExitDeadline = 8 * time.Second

// closePollInterval is how often the pid is re-checked while waiting.
const closePollInterval = 50 * time.Millisecond

// paneCloseTimeout bounds one kill-pane. A wedged wezterm must report, not hang
// the close.
const paneCloseTimeout = 15 * time.Second

// KillPane closes a pane: `wezterm cli kill-pane --pane-id <id>`.
//
// It REFUSES a dead pane, so a non-nil error is a report the caller must surface
// rather than a close it may assume happened. The pane id is passed as its own
// argv element, never interpolated into a shell string.
func KillPane(ctx context.Context, paneID string) error {
	if strings.TrimSpace(paneID) == "" {
		return errors.New(ctx, "no pane id to close")
	}
	runCtx, cancel := context.WithTimeout(ctx, paneCloseTimeout)
	defer cancel()
	var errOut bytes.Buffer
	command := exec.CommandContext(runCtx, "wezterm", "cli", "kill-pane", "--pane-id", paneID)
	command.Stderr = &errOut
	if err := command.Run(); err != nil {
		return errors.Wrapf(ctx, err, "wezterm refused to close pane %s (%s)",
			paneID, strings.TrimSpace(errOut.String()))
	}
	return nil
}

// TerminateSession sends SIGTERM and reports whether the pid died inside the
// deadline.
//
// It returns true when the pid is gone. A false return is "still alive after
// SIGTERM", which the caller must report as a FAILED close — never as success: a
// session that ignored the signal is still running, and a caller that read that as
// closed would leave a live process with no record of it.
//
// SIGTERM, never SIGKILL: a session gets the chance to write its own closer and
// exit cleanly, which is what makes the transcript readable afterwards.
//
// ⚠️ **A ZOMBIE reads as alive.** `kill(pid, 0)` succeeds while the process still
// exists as an unreaped zombie, so a target that is this process's OWN CHILD stays
// visible until someone reaps it — the wait then runs to the deadline and reports a
// failed close for a process that already exited. The real close path is not the
// target's parent, so it does not hit this; a caller that spawns what it closes
// must reap concurrently. Measured while writing the test for this function.
func TerminateSession(ctx context.Context, pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		// ESRCH means it was already gone — the close's goal, reached another way.
		return err == syscall.ESRCH
	}
	deadline := time.NewTimer(closeExitDeadline)
	defer deadline.Stop()
	ticker := time.NewTicker(closePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return !processAlive(pid)
		case <-ticker.C:
			if !processAlive(pid) {
				return true
			}
		}
	}
}
