// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"context"
	"errors"
)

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
	ids := row.SessionIDs()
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
//
// An unreadable index is an error, never an empty set: a snapshot built from an outage
// would probe nothing and the strip would decide from an empty liveness map.
func AllSessionIDs(
	ctx context.Context,
	client VaultTaskLister,
	vaults []VaultRef,
) ([]string, error) {
	rows, err := ScanTasks(ctx, client, vaults)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, row := range rows {
		if containsStr(TerminalStatuses, row.Status) || !row.HasLinks() {
			continue
		}
		for _, sid := range row.SessionIDs() {
			if seen[sid] {
				continue
			}
			seen[sid] = true
			out = append(out, sid)
		}
	}
	return out, nil
}

// ClearField clears one frontmatter key on one task page — the write half, wired to
// vault-cli (`vault-cli --vault <vault> task clear <name> <key>`).
type ClearField func(ctx context.Context, vault, taskName, key string) error

// ErrNoTaskWriter reports that the strip was asked to write without a ClearField.
var ErrNoTaskWriter = errors.New("fleet-reset: no task writer wired")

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
//
// The write goes through `clear` (vault-cli `task clear`), one call per LinkKey per row;
// the package rewrites no page itself.
func StripTaskLinks(
	ctx context.Context,
	client VaultTaskLister,
	vaults []VaultRef,
	dryRun bool,
	state *LinkState,
	clear ClearField,
) (candidates, stripped, keptLive int, err error) {
	rows, err := ScanTasks(ctx, client, vaults)
	if err != nil {
		return 0, 0, 0, err
	}
	linked := make([]TaskRow, 0, len(rows))
	for _, row := range rows {
		if row.HasLinks() && !containsStr(TerminalStatuses, row.Status) {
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
	if clear == nil {
		return len(strippable), 0, keptLive, ErrNoTaskWriter
	}
	for _, row := range strippable {
		if row.Vault == "" {
			return len(strippable), stripped, keptLive, errors.New(
				"fleet-reset: cannot resolve the vault of " + row.Name + "; pass --task-dir from a configured vault",
			)
		}
		for _, key := range LinkKeys {
			if clearErr := clear(ctx, row.Vault, row.Name, key); clearErr != nil {
				return len(strippable), stripped, keptLive, clearErr
			}
		}
		stripped++
	}
	return len(strippable), stripped, keptLive, nil
}
