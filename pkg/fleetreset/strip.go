// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

// TerminalStatuses are the statuses whose session link is history, not a resume target.
var TerminalStatuses = []string{"completed", "aborted", "hold"}

// Strippable reports whether a task may lose its links: only when EVERY id it carries is
// dead.
//
// ⚠️ **Gating on `claude_session_id` alone would be wrong twice over.** The strip removes the
// whole `metrics_sessions` block, and that block can name a **different, live** session — the
// task-binding server appends a second worker to an owned task and leaves `claude_session_id`
// intact, and the repo's rule is "alive if ANY id in the set is alive". And a task carrying
// only a `metrics_sessions` block would never be stripped at all.
func Strippable(row TaskRow, state *LinkState) bool {
	ids := SessionIDsOf(row.Frontmatter)
	if len(ids) == 0 {
		return false
	}
	for _, sid := range ids {
		if !state.Dead(sid) {
			return false
		}
	}
	return true
}

// AllSessionIDs is every session id carried by a linked, non-terminal task — the snapshot's
// input.
func AllSessionIDs(dirs []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, row := range ScanTasks(dirs) {
		if containsStr(TerminalStatuses, row.Status) || !HasLinks(row.Frontmatter) {
			continue
		}
		for _, sid := range SessionIDsOf(row.Frontmatter) {
			if seen[sid] {
				continue
			}
			seen[sid] = true
			out = append(out, sid)
		}
	}
	return out
}

// StripTaskLinks strips the links from every non-terminal task whose sessions are ALL dead,
// returning `(candidates, stripped, keptLive)`.
//
// ⚠️ **A terminal task is left byte-identical.** Its session link is history, not a resume
// target, and rewriting it would be an edit the reset has no reason to make. A non-terminal
// task whose sessions are not all dead is kept for the same kind of reason — it is still
// resumable, and unlinking it is what made 30 live sessions invisible to keep-alive on
// 2026-11-10.
//
// ⚠️ **`state` must be a snapshot taken BEFORE the stop**, so a dry run and a real run decide
// from the same measurements rather than from two different fleet states.
func StripTaskLinks(dirs []string, dryRun bool, state *LinkState) (candidates, stripped, keptLive int, err error) {
	rows := ScanTasks(dirs)
	linked := make([]TaskRow, 0, len(rows))
	for _, row := range rows {
		if HasLinks(row.Frontmatter) && !containsStr(TerminalStatuses, row.Status) {
			linked = append(linked, row)
		}
	}
	strippable := make([]TaskRow, 0, len(linked))
	for _, row := range linked {
		if Strippable(row, state) {
			strippable = append(strippable, row)
		}
	}
	keptLive = len(linked) - len(strippable)
	if dryRun {
		return len(strippable), 0, keptLive, nil
	}
	for _, row := range strippable {
		newFrontmatter := row.Frontmatter
		for _, key := range LinkKeys {
			newFrontmatter = StripKey(newFrontmatter, key)
		}
		if writeErr := WriteAtomic(row.Path, "---"+newFrontmatter+row.Rest); writeErr != nil {
			return len(strippable), stripped, keptLive, writeErr
		}
		stripped++
	}
	return len(strippable), stripped, keptLive, nil
}
