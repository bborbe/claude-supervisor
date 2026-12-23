// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package selfexit ends a finished session's own process, so its memory and its
// spawn-cap slot are released without anyone typing `/exit`.
//
// It refuses unless every condition holds, because a wrong exit kills work in
// flight. In order, first failure wins:
//
//  1. The session id is known and the session registry names its pid.
//  2. The session has a terminal of its own to end (see terminal.go). A headless
//     worker has none: it inherits its spawner's `$WEZTERM_PANE`, and ending that
//     would kill the manager.
//  3. A task, goal or topic page proves the work is finished, handed over or
//     parked on a watched future instant (see anchor.go, park.go).
//  4. The attention store holds no open question of this session (see gate.go).
//
// ⚠️ Closing the tab is not enough. A cc-* launcher runs claude under a dtach
// server, and killing the pane only kills the viewer: the session keeps running
// with no terminal, where nobody can type `/exit` into it. A dtach-held session is
// therefore ended through its dtach socket, whether or not a tab shows it.
package selfexit

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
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
	// VaultConfigs lists the configured vaults.
	VaultConfigs func(ctx context.Context) []VaultConfig
	// KillPane closes one WezTerm pane.
	KillPane func(ctx context.Context, paneID string) error
	// EndDtach ends the session a dtach socket holds.
	EndDtach func(ctx context.Context, socket string) error

	Stdout io.Writer
	Stderr io.Writer
}

// NewDeps wires the live system.
func NewDeps() Deps {
	home, _ := os.UserHomeDir()
	return Deps{
		Getenv:       os.Getenv,
		Home:         home,
		Now:          time.Now(),
		Processes:    pkg.ReadDtachSnapshot,
		Panes:        listPanes,
		VaultConfigs: listVaultConfigs,
		KillPane:     killPane,
		EndDtach:     pkg.DtachKill,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
	}
}

// Run decides whether session sid may exit and, unless dryRun, takes the exit.
// An empty sid falls back to the environment.
func Run(ctx context.Context, deps Deps, sid string, dryRun bool) int {
	sid = firstNonEmpty(sid, deps.Getenv("SESSION_ID"), deps.Getenv("CLAUDE_CODE_SESSION_ID"))
	if sid == "" {
		return deps.refuse("no session id — pass --session or set $CLAUDE_CODE_SESSION_ID")
	}
	rec := deps.registryRecord(sid)
	target, why := deps.resolveTerminal(ctx, rec)
	if why != "" {
		return deps.refuse(why)
	}
	reason, why := deps.finishedReason(ctx, sid, rec.Entrypoint == headlessEntrypoint)
	if why != "" {
		return deps.refuse(why)
	}
	clear, note := deps.gateState(ctx, sid)
	if !clear {
		return deps.refuse(note)
	}
	_, _ = fmt.Fprintf(deps.Stdout, "SELF-EXIT: exit — %s, %s, %s\n", reason, note, target)
	if dryRun {
		return ExitTaken
	}
	return deps.end(ctx, target)
}

// end takes the exit. Nothing after a successful EndDtach is guaranteed to run:
// this process is a child of the session it just ended.
func (d Deps) end(ctx context.Context, target terminal) int {
	for _, pane := range target.panes {
		if err := d.KillPane(ctx, pane); err != nil {
			if target.socket == "" {
				return d.refuse(fmt.Sprintf("kill-pane failed (%v)", err))
			}
			// The tab only shows the session; ending the session is what counts.
			d.warn(fmt.Sprintf("kill-pane %s failed (%v) — ending the dtach session anyway", pane, err))
		}
	}
	if target.socket == "" {
		return ExitTaken
	}
	if err := d.EndDtach(ctx, target.socket); err != nil {
		return d.refuse(fmt.Sprintf("ending the dtach session failed (%v)", err))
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
