// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package openitems reads a session's open-items ledger.
package openitems

import (
	"os"
	"path/filepath"
	"strings"
)

// FilenameCandidates is the filename stems a vault task title may live under.
//
// ⚠️ A title carrying a path (`~/.claude/commands/open.md`) cannot be a filename verbatim:
// `/` is the one byte a POSIX filename cannot hold, so the vault writes `.` in its place and
// the two strings stop matching. A resolver that re-derives the file from the human title
// must apply the same substitution, or it reports "no such file" for a task sitting right
// there — indistinguishable from the task never having existed.
func FilenameCandidates(title string) []string {
	out := []string{title}
	if !strings.Contains(title, "/") {
		return out
	}
	// ⚠️ Not a plain one-for-one: the observed pair is
	// `~/.claude/commands/open.md` -> `~.claude.commands.open.md`, the `/.` collapsing to a
	// single `.` rather than doubling. The exact rule is inferred from one measured
	// filename, so BOTH readings are emitted — a resolver only has to FIND the file, and a
	// candidate that misses costs one stat().
	collapsed := strings.ReplaceAll(strings.ReplaceAll(title, "/.", "."), "/", ".")
	out = append(out, collapsed)
	if plain := strings.ReplaceAll(title, "/", "."); plain != collapsed {
		out = append(out, plain)
	}
	return out
}

// TaskState is the verdict on an entry's task target.
type TaskState string

const (
	// StateNone means the entry names no task at all, so it makes no file claim to
	// falsify — an `asked-of-you` resolves on the operator's answer and legitimately
	// has none.
	StateNone TaskState = "none"
	// StateOK means a real file backs the entry's claim.
	StateOK TaskState = "ok"
	// StateUnresolvable means the entry DOES claim a task and no file backs it, so its
	// `resolves on: task file status: completed` can never fire.
	StateUnresolvable TaskState = "unresolvable"
	// StateUnknown means no task directory was searchable at all.
	//
	// ⚠️ **This must NOT collapse into `unresolvable`.** Calling it unresolvable asserts
	// "no such task" from a search that never ran — the same positive-claim-from-a-failed-
	// lookup shape this check exists to remove, merely inverted — and it would flag every
	// entry on a host without vault-cli.
	StateUnknown TaskState = "unknown"
)

// Exists is the file probe, injected so the decision is testable without a filesystem.
type Exists func(path string) bool

// TargetState is the (state, path) verdict for an entry's task target.
func TargetState(item map[string]any, dirs []string, exists Exists) (TaskState, string) {
	title, _ := item["task"].(string)
	if title == "" {
		return StateNone, ""
	}
	if stored, _ := item["task_path"].(string); stored != "" && exists(stored) {
		return StateOK, stored
	}
	if len(dirs) == 0 {
		return StateUnknown, ""
	}
	if path := resolveTask(title, dirs, exists); path != "" {
		return StateOK, path
	}
	return StateUnresolvable, ""
}

// resolveTask is the absolute path of the vault file backing `title`, or "".
func resolveTask(title string, dirs []string, exists Exists) string {
	if title == "" {
		return ""
	}
	for _, name := range FilenameCandidates(title) {
		for _, dir := range dirs {
			path := filepath.Join(dir, name+".md")
			if exists(path) {
				return path
			}
		}
	}
	return ""
}

// OsExists is the production file probe.
func OsExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
