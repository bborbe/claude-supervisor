// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// otherTerminalTimeout bounds one osascript call. A hung terminal must not hold
// the jump request open.
const otherTerminalTimeout = 5 * time.Second

// otherTerminalFocused is what a focus script prints after it focused a tab.
const otherTerminalFocused = "focused"

// OtherTerminalFocus names the tab a focus brought forward.
type OtherTerminalFocus struct {
	// Terminal is the application, e.g. "ghostty".
	Terminal string
	// TTY is the tab's tty, with the `/dev/` prefix.
	TTY string
}

// OtherTerminal focuses the tab of a session that no WezTerm pane shows.
//
// WezTerm is the primary terminal and is never handled here: this is the
// best-effort fallback for a session shown in Ghostty or iTerm2.
type OtherTerminal interface {
	// Focus brings the tab showing pid's session forward. It returns nil when no
	// supported terminal shows the session, and an error when one could not be
	// asked: "not there" and "could not look" stay different answers.
	Focus(ctx context.Context, pid int) (*OtherTerminalFocus, error)
}

// NewOtherTerminal creates an OtherTerminal. The daemon passes ReadDtachSnapshot
// and RunOsascript; a test passes fixtures.
func NewOtherTerminal(
	readSnapshot func(ctx context.Context) (DtachSnapshot, error),
	runScript func(ctx context.Context, script string, tty string) (string, error),
) OtherTerminal {
	return &otherTerminal{readSnapshot: readSnapshot, runScript: runScript}
}

type otherTerminal struct {
	readSnapshot func(ctx context.Context) (DtachSnapshot, error)
	runScript    func(ctx context.Context, script string, tty string) (string, error)
}

// otherTerminalApp is one supported application.
type otherTerminalApp struct {
	name string
	// binary is the path suffix of the application's main process. The process
	// table is asked first because AppleScript starts an application that is not
	// running.
	binary string
	// script takes a tty as its argument and prints otherTerminalFocused when it
	// focused the tab on it.
	script string
}

var otherTerminalApps = []otherTerminalApp{
	{
		name:   "ghostty",
		binary: "/Ghostty.app/Contents/MacOS/ghostty",
		script: `on run argv
	set wanted to item 1 of argv
	tell application "Ghostty"
		repeat with candidate in terminals
			if tty of candidate is wanted then
				focus candidate
				activate
				return "focused"
			end if
		end repeat
	end tell
	return ""
end run`,
	},
	{
		name:   "iterm2",
		binary: "/iTerm.app/Contents/MacOS/iTerm2",
		script: `on run argv
	set wanted to item 1 of argv
	tell application "iTerm"
		repeat with aWindow in windows
			repeat with aTab in tabs of aWindow
				repeat with aSession in sessions of aTab
					if tty of aSession is wanted then
						select aWindow
						select aTab
						select aSession
						activate
						return "focused"
					end if
				end repeat
			end repeat
		end repeat
	end tell
	return ""
end run`,
	},
}

func (o *otherTerminal) Focus(ctx context.Context, pid int) (*OtherTerminalFocus, error) {
	snapshot, err := o.readSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table")
	}
	ttys := snapshot.sessionTTYs(pid)
	var failure error
	for _, app := range otherTerminalApps {
		if !snapshot.runs(app.binary) {
			continue
		}
		for _, tty := range ttys {
			out, err := o.runScript(ctx, app.script, tty)
			if err != nil {
				glog.V(2).Infof("focus %s in %s failed: %v", tty, app.name, err)
				failure = errors.Wrapf(ctx, err, "ask %s for %s", app.name, tty)
				// The next tty would ask the same application the same way.
				break
			}
			if strings.TrimSpace(out) == otherTerminalFocused {
				return &OtherTerminalFocus{Terminal: app.name, TTY: tty}, nil
			}
		}
	}
	return nil, failure
}

// sessionTTYs returns the ttys (with the `/dev/` prefix) of the terminals showing
// pid's session: its dtach clients, or its own tty when dtach does not hold it.
//
// A pid that is not a claude has none: a killed session leaves its registry entry,
// and its pid can belong to any program by now.
func (s DtachSnapshot) sessionTTYs(pid int) []string {
	proc := s.byPID()[pid]
	if !proc.isClaude() {
		return nil
	}
	if socket := s.OwnSocketForPID(pid); socket != "" {
		return s.ClientTTYs(socket)
	}
	tty := strings.TrimPrefix(proc.TTY, "/dev/")
	if tty == "" || tty == "??" {
		return nil
	}
	return []string{"/dev/" + tty}
}

// runs reports whether a process whose program path ends in binary is running.
func (s DtachSnapshot) runs(binary string) bool {
	for _, proc := range s {
		program, _, _ := strings.Cut(proc.Args, " ")
		if strings.HasSuffix(program, binary) {
			return true
		}
	}
	return false
}

// RunOsascript runs script with tty as its argument and returns its output.
func RunOsascript(ctx context.Context, script string, tty string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, otherTerminalTimeout)
	defer cancel()
	// #nosec G204 -- script is a compile-time literal; tty is an argument of it,
	// never part of its source.
	out, err := exec.CommandContext(runCtx, "/usr/bin/osascript", "-e", script, tty).CombinedOutput()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "osascript: %s", strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
