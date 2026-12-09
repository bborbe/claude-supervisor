// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closeline is the one producer of the sweep's `✅ DONE — CLOSE:` action
// line, ported from `scripts/close-line.py`.
//
// It is a leaf package on purpose: both `pkg` (the `claude-wrapper close-line`
// subcommand) and `pkg/sweepgate` (the board render) call it, and `pkg` imports
// `pkg/sweepgate`, so putting the render in `pkg` would be an import cycle. It
// imports only the standard library.
package closeline

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// LivenessLive / LivenessParked / LivenessAbsent / LivenessUnknown are the
	// caller's liveness verdict words.
	LivenessLive    = "live"
	LivenessParked  = "parked"
	LivenessAbsent  = "absent"
	LivenessUnknown = "unknown"

	// CloserClosed / CloserParked / CloserOpen / CloserUnreadable are the
	// newest-closer read words.
	CloserClosed     = "closed"
	CloserParked     = "parked"
	CloserOpen       = "open"
	CloserUnreadable = "unreadable"

	defaultPluginRoot = "~/.claude/plugins/marketplaces/claude-supervisor"
	action            = "run /vault-cli:sync-progress + /vault-cli:session-close"
	candidateSuffix   = "terminal, liveness UNVERIFIED"
	closedSuffix      = "session already closed clean — the close it asks for has run"
	parkedSuffix      = "session parked on the operator's own decision — its gate is already in their queue"
)

var runnableLiveness = map[string]bool{LivenessLive: true, LivenessParked: true}

var (
	livenessWords = map[string]bool{
		LivenessLive: true, LivenessParked: true, LivenessAbsent: true, LivenessUnknown: true,
	}
	closerWords = map[string]bool{
		CloserClosed: true, CloserParked: true, CloserOpen: true, CloserUnreadable: true,
	}
)

// PluginRoot resolves the plugin root the re-check command is built from: the
// override, else `CLOSE_LINE_PLUGIN_ROOT`, else the marketplace clone, tilde-expanded.
func PluginRoot(override string) string {
	root := override
	if root == "" {
		root = os.Getenv("CLOSE_LINE_PLUGIN_ROOT")
	}
	if root == "" {
		root = defaultPluginRoot
	}
	return expandTilde(root)
}

// RecheckCommand is the exact command a reader runs to re-settle the line.
func RecheckCommand(session, root string) string {
	return fmt.Sprintf("python3 %s/scripts/session-liveness.py --check %s", root, session)
}

// Stamp is the emission moment, ISO-8601 in UTC, second precision, Z-suffixed.
func Stamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// sid8 is the display handle. Short here is correct — the full id rides the re-check.
func sid8(session string) string {
	if len(session) > 8 {
		return session[:8]
	}
	return session
}

// Render returns the line and whether it is runnable (exit 0). A `closed` or
// `parked` newest closer renders the candidate even on a live verdict.
func Render(task, session, liveness, closer string, now time.Time, root string) (string, bool) {
	sid := sid8(session)
	switch closer {
	case CloserClosed:
		return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, closedSuffix), false
	case CloserParked:
		return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, parkedSuffix), false
	}
	if runnableLiveness[liveness] {
		return fmt.Sprintf(
			"✅ DONE — CLOSE: %s [%s] — verified %s · re-check: %s · %s",
			task, sid, Stamp(now), RecheckCommand(session, root), action,
		), true
	}
	return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, candidateSuffix), false
}

// Run parses the close-line flags, renders the line and returns the exit code:
// 0 runnable, 1 candidate, 2 usage error. Ported from `close-line.py`'s main.
func Run(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("close-line", flag.ContinueOnError)
	fs.SetOutput(errOut)
	task := fs.String("task", "", "the task name, verbatim")
	session := fs.String("session", "", "the FULL session id")
	liveness := fs.String("liveness", "", "the caller's own verdict, taken this run")
	closer := fs.String("closer", "", "the caller's own newest-closer read; omit if not taken")
	nowStr := fs.String("now", "", "override the stamp (ISO-8601)")
	pluginRoot := fs.String("plugin-root", "", "override the plugin root")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *task == "" || *session == "" || !livenessWords[*liveness] {
		fmt.Fprintln(errOut, "close-line: --task, --session and a valid --liveness are required")
		return 2
	}
	if *closer != "" && !closerWords[*closer] {
		fmt.Fprintf(errOut, "close-line: --closer %q is not a closer verdict\n", *closer)
		return 2
	}
	now := time.Now().UTC()
	if *nowStr != "" {
		parsed, err := time.Parse(time.RFC3339, strings.Replace(*nowStr, "Z", "+00:00", 1))
		if err != nil {
			fmt.Fprintf(errOut, "close-line: --now is not ISO-8601: %s\n", *nowStr)
			return 2
		}
		now = parsed.UTC()
	}
	line, runnable := Render(*task, *session, *liveness, *closer, now, PluginRoot(*pluginRoot))
	fmt.Fprintln(out, line)
	if runnable {
		return 0
	}
	return 1
}

// expandTilde resolves a leading `~/`, which exec does not expand for a flag value.
func expandTilde(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}
