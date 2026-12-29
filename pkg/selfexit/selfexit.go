// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

const (
	// ExitTaken means the exit was taken, or would be under a dry run.
	ExitTaken = 0
	// ExitRefused means a named condition refused; the reason is on stdout.
	ExitRefused = 10
	// ExitUsage means the arguments could not be read.
	ExitUsage = 2
)

// headlessEntrypoint marks a headless SDK query in the session registry.
const headlessEntrypoint = "sdk-cli"

// Deps carries what the decision reads and the two acts it may take.
type Deps struct {
	// Getenv reads one environment variable; every path and address override
	// comes through it.
	Getenv func(string) string
	// Home is the user's home directory.
	Home string
	// Now is the instant a park is compared against.
	Now time.Time
	// Processes reads the process table once.
	Processes func(ctx context.Context) (pkg.DtachSnapshot, error)
	// Panes lists the WezTerm panes. An error reads as "no pane proven".
	Panes func(ctx context.Context) ([]Pane, error)
	// Pages reads the task, goal and topic pages.
	Pages PageReader
	// Holds is where the operator's session holds are read.
	Holds sessionholds.Deps
	// VerdictWait bounds the wait for the session's closer to reach its transcript.
	VerdictWait time.Duration
	// KillPane closes one WezTerm pane.
	KillPane func(ctx context.Context, paneID string) error
	// Terminate signals one process and reports whether it is gone.
	Terminate func(ctx context.Context, pid int) bool
	// SelfPID is this command's own pid.
	SelfPID int

	Stdout io.Writer
	Stderr io.Writer
}

// NewDeps wires the live system.
func NewDeps(now libtime.CurrentDateTimeGetter) Deps {
	home, _ := os.UserHomeDir()
	return Deps{
		Getenv:    os.Getenv,
		Home:      home,
		Now:       now.Now().Time(),
		Processes: pkg.ReadDtachSnapshot,
		Panes:     listPanes,
		Pages:     newPageReader(),
		Holds:     sessionholds.DefaultDeps(),

		VerdictWait: verdictWait,

		KillPane:  killPane,
		Terminate: terminate,
		SelfPID:   os.Getpid(),
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
	}
}

// Run decides whether session sid may exit and, unless dryRun, takes the exit.
// An empty sid means the calling session. A named one that is not the caller can
// only be asked about: its real run always refuses, and the dry run says so.
func Run(ctx context.Context, deps Deps, sid string, dryRun bool) int {
	named := sid != ""
	sid = firstNonEmpty(sid, deps.Getenv("CLAUDE_CODE_SESSION_ID"))
	if sid == "" {
		return deps.refuse("no session id — pass --session or set $CLAUDE_CODE_SESSION_ID")
	}
	target, why := deps.resolveTerminal(ctx, sid)
	if why != "" {
		return deps.refuse(why)
	}
	if !target.isCaller && (!dryRun || !named) {
		// A foreign id, or a stale registry entry whose pid was reused: the checks
		// below would judge one session and the signal would hit another.
		return deps.refuse(fmt.Sprintf("pid %d does not run this command — a session may only end itself", target.pid))
	}
	reason, why := deps.finishedReason(ctx, sid, target)
	if why != "" {
		return deps.refuse(why)
	}
	clear, note := deps.gateState(ctx, sid)
	if !clear {
		return deps.refuse(note)
	}
	if !target.isCaller {
		note += " (asked from outside: only that session itself can take this exit)"
	}
	_, _ = fmt.Fprintf(deps.Stdout, "SELF-EXIT: exit — %s, %s, %s\n", reason, note, target)
	if dryRun {
		return ExitTaken
	}
	return deps.end(ctx, target)
}

// end takes the exit. A dtach-held session is ended before the tabs showing it are
// closed: the other order leaves claude running with no terminal when it fails.
func (d Deps) end(ctx context.Context, target terminal) int {
	if target.socket != "" && !d.Terminate(ctx, target.pid) {
		return d.refuse(fmt.Sprintf("pid %d is still running after SIGTERM", target.pid))
	}
	for _, pane := range target.panes {
		if err := d.KillPane(ctx, pane); err != nil {
			if target.socket == "" {
				return d.refuse(fmt.Sprintf("kill-pane failed (%v)", err))
			}
			// The session is gone, and most tabs close with it.
			d.warn(fmt.Sprintf("kill-pane %s failed (%v)", pane, err))
		}
	}
	return ExitTaken
}

func (d Deps) refuse(reason string) int {
	_, _ = fmt.Fprintf(d.Stdout, "SELF-EXIT: stay — %s\n", reason)
	return ExitRefused
}

func (d Deps) warn(message string) {
	_, _ = fmt.Fprintf(d.Stderr, "WARN: %s\n", message)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
