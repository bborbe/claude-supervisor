// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package reapline is the Go port of `scripts/reap-line.py`: the reap hand-over,
// emitted only when the recipient can actually be reached.
//
// A reap is decided from the caller's roster, which retains ended sessions, while
// `SendMessage` addresses live sessions only. So a reap whose remedy is "nudge the
// session to close itself" has no recipient whenever the session has already
// ended — the common case for a task reading `completed` with zero open boxes.
//
// Only `live` delivers. Every other verdict renders the moot line, which carries
// no recipient and authorises nothing. `parked` is deliberately NOT deliverable
// here, unlike `close-line.py` where it is runnable: the reap half is moot for a
// session already accounted for by an open gate.
package reapline

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The four liveness words a caller may supply.
const (
	// LivenessLive is the one verdict that names a reachable recipient.
	LivenessLive = "live"
	// LivenessParked is live-but-gated; the reap half is moot for it.
	LivenessParked = "parked"
	// LivenessAbsent is a session the probe proved gone.
	LivenessAbsent = "absent"
	// LivenessUnknown is a verdict about the argument, not the session.
	LivenessUnknown = "unknown"
)

// Moot is the whole of the moot render, verbatim and with no task name.
const Moot = "reap moot — no live recipient"

// ReapEvidence is the task-form evidence. It is NON-AUTHORISING by design: the
// leg sends the disk facts and says the operator has not answered.
const ReapEvidence = "status: completed · phase: done · 0 open boxes — non-authorising, " +
	"the operator has not answered; close yourself with " +
	"/vault-cli:sync-progress + /vault-cli:session-close"

// SubjectEvidence is the manager-subject reap's evidence.
//
// It is a SECOND constant rather than a reuse of ReapEvidence: a manager has no
// task file, so naming the task close verbs would hand it two commands that cannot
// run on a goal page.
const SubjectEvidence = "your subject is terminal on disk — non-authorising, the operator has not " +
	"answered; close yourself with /supervisor:close, or /exit when no task is " +
	"anchored"

// DefaultPluginRoot is the fallback plugin root the re-check command is built from.
const DefaultPluginRoot = "~/.claude/plugins/marketplaces/claude-supervisor"

// PluginRootEnv overrides the plugin root without a flag.
const PluginRootEnv = "REAP_LINE_PLUGIN_ROOT"

// deliverable is the one verdict that names a reachable recipient.
var deliverable = map[string]struct{}{LivenessLive: {}}

// PluginRoot resolves the plugin root the re-check command is built from.
//
// An absolute expanduser path rather than an inherited `${CLAUDE_PLUGIN_ROOT}`, so
// the line is runnable by a reader whose shell does not carry the variable.
func PluginRoot(override string) string {
	root := override
	if root == "" {
		root = os.Getenv(PluginRootEnv)
	}
	if root == "" {
		root = DefaultPluginRoot
	}
	return expandUser(root)
}

// RecheckCommand is the exact command a reader runs to re-settle liveness.
//
// The full session id, never a prefix: a shortened id can turn a live recipient
// into a moot verdict.
func RecheckCommand(session, root string) string {
	return "python3 " + PluginRoot(root) + "/scripts/session-liveness.py --check " + session
}

// Stamp renders the emission moment, ISO-8601 in UTC, second precision, Z-suffixed.
func Stamp(now time.Time) string {
	return now.UTC().Format("2006-01-02T15:04:05Z")
}

// ReapLine renders the deliverable task reap, or the moot verdict.
func ReapLine(task, session, liveness string, now time.Time, root string) string {
	if _, ok := deliverable[liveness]; !ok {
		return Moot
	}
	return "✅ REAP: " + task + " [" + sid8(session) + "] — verified " + Stamp(now) +
		" · SendMessage " + session + ": " + ReapEvidence +
		" · re-check: " + RecheckCommand(session, root)
}

// SubjectReapLine renders the same hand-over for a MANAGER whose SUBJECT is
// terminal.
//
// The three reads ride the line, and that is the point of it: a manager reap is
// decided from a page rather than a task, so a reader who cannot see the subject's
// status, the recorded manager_session_id and the liveness verdict has no way to
// check the decision.
//
// `roster` is the ADDRESS, a different string from the session id. When the caller
// has no roster name the line falls back to the id, which is the recipient's
// identity rather than an address.
func SubjectReapLine(subject, kind, status, session, liveness string, now time.Time, root, roster string) string {
	if _, ok := deliverable[liveness]; !ok {
		return Moot
	}
	recipient := roster
	if recipient == "" {
		recipient = session
	}
	return "✅ REAP: " + subject + " [" + sid8(session) + "] — subject " + kind + " status: " + status +
		" · manager_session_id: " + session + " · liveness: LIVE · verified " + Stamp(now) +
		" · SendMessage " + recipient + ": " + SubjectEvidence +
		" · re-check: " + RecheckCommand(session, root)
}

// sid8 is the display handle. Short here is correct — the full id rides the line.
//
// Sliced by rune, not by byte: Python slices a str by code point, and a byte slice
// would cut a non-ASCII value mid-rune and emit invalid UTF-8.
func sid8(session string) string {
	runes := []rune(session)
	if len(runes) <= 8 {
		return session
	}
	return string(runes[:8])
}

// expandUser resolves a leading `~` the way `os.path.expanduser` does.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
