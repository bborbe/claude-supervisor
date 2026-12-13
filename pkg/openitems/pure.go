// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package openitems reads a session's open-items ledger.
package openitems

import (
	"encoding/json"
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

// Migrate heals an entry written before `answered` was removed as a state, and reports
// whether it changed anything so `Load` can persist the normalisation.
//
// ⚠️ **The writer fix was forward-only**, so a ledger annotated under the old code kept a
// stored `state: answered` that no longer means anything — and on a pushed/asked-of-me entry
// it still read as though the operator had replied. Normalising on READ is what clears
// those, in every session, without anyone re-annotating.
func Migrate(item map[string]any) bool {
	before, _ := marshal(item)
	for _, key := range []string{
		"note", "noted_at", "held_in_pane",
		// The origin record, the withdrawal stamp and the board link are all forward-only:
		// entries written before each existed carry no key, and healing them to an explicit
		// nil keeps the schema uniform so a reader tells "never set" from "missing" by one
		// field rather than by testing for absence. NOT back-filled — none is recoverable
		// from an entry's data, which is why each had to be added at the write site.
		"origin_pane", "origin_session", "withdrawn_at",
		"card_item_id", "card_options", "card_recommend",
	} {
		if _, ok := item[key]; !ok {
			item[key] = nil
		}
	}
	kind, _ := item["kind"].(string)
	if kind != "asked-of-you" {
		if item["answer"] != nil || item["answered_at"] != nil {
			if item["note"] == nil {
				item["note"] = item["answer"]
			}
			if item["noted_at"] == nil {
				item["noted_at"] = item["answered_at"]
			}
			item["answer"] = nil
			item["answered_at"] = nil
		}
		if item["state"] == "answered" {
			item["state"] = "open"
		}
		return changed(item, before)
	}
	if item["state"] == "answered" {
		item["state"] = "closed"
		if item["closed_at"] == nil {
			item["closed_at"] = item["answered_at"]
		}
		if item["closed_evidence"] == nil {
			item["closed_evidence"] = "operator answered in session: " + asText(item["answer"])
		}
	}
	return changed(item, before)
}

// asText renders a value the way Python's `%s` would for the evidence string.
func asText(value any) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// marshal is a stable snapshot used to detect a change.
func marshal(item map[string]any) (string, error) {
	raw, err := json.Marshal(item)
	return string(raw), err
}

// changed reports whether the entry differs from its snapshot.
func changed(item map[string]any, before string) bool {
	after, _ := marshal(item)
	return after != before
}
