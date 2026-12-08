// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// The sweep's `✅ DONE — CLOSE:` action line, ported from `scripts/close-line.py`.
//
// The line is correct at emission and can decay before the operator reads it, so it
// carries BOTH its verification moment and the exact command that re-checks it. A
// `closed` or `parked` newest-closer read suppresses the runnable line even on a
// live verdict: a session that already ran its close is live for as long as its
// process holds the socket, so liveness alone cannot see the instruction is void.
const (
	// CloseLineLivenessLive / Parked / Absent / Unknown are the caller's liveness words.
	CloseLineLivenessLive    = "live"
	CloseLineLivenessParked  = "parked"
	CloseLineLivenessAbsent  = "absent"
	CloseLineLivenessUnknown = "unknown"

	// CloseLineCloserClosed / Parked / Open / Unreadable are the newest-closer words.
	CloseLineCloserClosed     = "closed"
	CloseLineCloserParked     = "parked"
	CloseLineCloserOpen       = "open"
	CloseLineCloserUnreadable = "unreadable"

	closeLineDefaultPluginRoot = "~/.claude/plugins/marketplaces/claude-supervisor"
	closeLineAction            = "run /vault-cli:sync-progress + /vault-cli:session-close"
	closeLineCandidateSuffix   = "terminal, liveness UNVERIFIED"
	closeLineClosedSuffix      = "session already closed clean — the close it asks for has run"
	closeLineParkedSuffix      = "session parked on the operator's own decision — its gate is already in their queue"
)

// closeLineRunnableLiveness is the set whose verdict makes the line runnable.
var closeLineRunnableLiveness = map[string]bool{
	CloseLineLivenessLive:   true,
	CloseLineLivenessParked: true,
}

var (
	closeLineLivenessWords = map[string]bool{
		CloseLineLivenessLive: true, CloseLineLivenessParked: true,
		CloseLineLivenessAbsent: true, CloseLineLivenessUnknown: true,
	}
	closeLineCloserWords = map[string]bool{
		CloseLineCloserClosed: true, CloseLineCloserParked: true,
		CloseLineCloserOpen: true, CloseLineCloserUnreadable: true,
	}
)

// CloseLinePluginRoot resolves the plugin root the re-check command is built from:
// the override, else `CLOSE_LINE_PLUGIN_ROOT`, else the marketplace clone, tilde-expanded.
func CloseLinePluginRoot(override string) string {
	root := override
	if root == "" {
		root = os.Getenv("CLOSE_LINE_PLUGIN_ROOT")
	}
	if root == "" {
		root = closeLineDefaultPluginRoot
	}
	return expandTilde(root)
}

// CloseLineRecheckCommand is the exact command a reader runs to re-settle the line.
func CloseLineRecheckCommand(session, root string) string {
	return fmt.Sprintf("python3 %s/scripts/session-liveness.py --check %s", root, session)
}

// CloseLineStamp is the emission moment, ISO-8601 in UTC, second precision, Z-suffixed.
func CloseLineStamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// closeLineSid8 is the display handle. Short here is correct — the full id rides the re-check.
func closeLineSid8(session string) string {
	if len(session) > 8 {
		return session[:8]
	}
	return session
}

// RenderCloseLine returns the line and whether it is runnable (exit 0). A `closed`
// or `parked` newest closer renders the candidate even on a live verdict.
func RenderCloseLine(
	task, session, liveness, closer string,
	now time.Time,
	root string,
) (line string, runnable bool) {
	sid := closeLineSid8(session)
	switch closer {
	case CloseLineCloserClosed:
		return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, closeLineClosedSuffix), false
	case CloseLineCloserParked:
		return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, closeLineParkedSuffix), false
	}
	if closeLineRunnableLiveness[liveness] {
		return fmt.Sprintf(
			"✅ DONE — CLOSE: %s [%s] — verified %s · re-check: %s · %s",
			task, sid, CloseLineStamp(now), CloseLineRecheckCommand(session, root), closeLineAction,
		), true
	}
	return fmt.Sprintf("🔧 CLOSE-ME CANDIDATE: %s [%s] — %s", task, sid, closeLineCandidateSuffix), false
}

// RunCloseLine parses the close-line flags, renders the line and returns the exit
// code: 0 runnable, 1 candidate, 2 usage error. Ported from `close-line.py`'s main.
func RunCloseLine(argv []string, out, errOut io.Writer) int {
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
	if *task == "" || *session == "" || !closeLineLivenessWords[*liveness] {
		fmt.Fprintln(errOut, "close-line: --task, --session and a valid --liveness are required")
		return 2
	}
	if *closer != "" && !closeLineCloserWords[*closer] {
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
	line, runnable := RenderCloseLine(
		*task, *session, *liveness, *closer, now, CloseLinePluginRoot(*pluginRoot),
	)
	fmt.Fprintln(out, line)
	if runnable {
		return 0
	}
	return 1
}
