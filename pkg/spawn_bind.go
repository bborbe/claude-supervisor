// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"strings"

	"github.com/bborbe/errors"
)

// bindSpawnedTask binds a headless-spawned session to the task the spawn request
// named, honouring the ownership rule vault-cli already implements in
// pkg/ops/workon.go persistSessionAndMetrics: stamp `claude_session_id` ONLY when
// it is empty, and ALWAYS append the incoming session to `metrics_sessions`.
//
// ⚠️ The ownership branch is the point of this method. An unconditional write of
// `claude_session_id` would bind the new session by stealing a task another live
// session already owns: that passes "the field names the spawned id" and fails the
// rule that the original owner is left intact. So the current id is read first:
//
//   - empty → set it (`vault-cli task set … claude_session_id …`) AND set
//     `status: in_progress`, action "stamped"
//   - held  → leave it intact — the owner's status is left as is too — record this
//     session in metrics_sessions only, action "appended"
//
// ⚠️ The status write is the other half of ownership, not a nicety. The binding
// guide counts a task as active iff `status: in_progress`, so a spawned worker's
// task left at `next` makes its open PR read UNOWNED even though a live worker
// owns it. Measured 2026-12-08: `bborbe/claude-supervisor#1232` (worker
// 4ee61b33) and `#1229` (worker ffd31c40) both read unowned on both stages while
// their workers were live. It runs only on the stamping branch: demoting a task
// another live session owns would be a second bug, and that owner's status is
// theirs to set.
//
// Both the read and the two writes shell out to `vault-cli` rather than writing
// task frontmatter directly: vault-cli owns the ownership rule, and a second
// writer would fork it into two implementations that can drift. The metrics append
// runs in BOTH cases — that is the same "always append" the work-on path performs,
// and the spec accepts the duplicate-id append it can produce.
//
// An empty task returns ("", nil) and does nothing, so a spawn that names no task
// writes nothing and reports no `bind` key. A bind failure is returned as an
// error; the caller reports it in the spawn reply without failing the spawn,
// because by the time this runs the child is already live.
func (s *RosterToolServer) bindSpawnedTask(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	replaceSessionID string,
) (string, error) {
	task := strings.TrimSpace(body.Task)
	if task == "" {
		return "", nil
	}
	vault := strings.TrimSpace(body.Vault)
	if vault == "" {
		return "", errors.Errorf(
			ctx,
			"cannot bind task %q to session %s: the spawn named no vault, so there is no "+
				"vault-cli to bind through — a task-bearing headless spawn must name its vault",
			task,
			sessionID,
		)
	}
	if s.Runner == nil {
		return "", errors.Errorf(
			ctx,
			"cannot bind task %q to session %s: no command runner is wired",
			task,
			sessionID,
		)
	}
	status, err := s.taskStatus(ctx, vault, task)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read status of task %q", task)
	}
	owner, err := s.taskClaudeSessionID(ctx, vault, task)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read claude_session_id of task %q", task)
	}
	// ⚠️ Accepted last-write-wins race, the same one vault-cli's own work-on path
	// documents (pkg/ops/workon.go persistSessionAndMetrics): two spawns onto the
	// same unowned task can both read empty and both stamp, and the later write
	// wins. vault-cli offers no compare-and-set, so a fix belongs there, not in a
	// second implementation here — mirroring its rule is the whole point.
	// A page carrying the STALE id the open decision abandoned (no transcript) is
	// overwritten: the open created a fresh session, and leaving the dead id in
	// place would make the next tick create yet another worker beside this one.
	action := OpenBindAppended
	stale := strings.TrimSpace(replaceSessionID)
	if owner == "" || (stale != "" && strings.TrimSpace(owner) == stale) {
		if _, err := s.runVaultCLI(
			ctx, vault, "task", "set", task, "claude_session_id", sessionID,
		); err != nil {
			return "", errors.Wrapf(ctx, err, "stamp claude_session_id of task %q", task)
		}
		// ⚠️ The session id alone leaves the row inactive: the binding guide counts a
		// task as active iff `status: in_progress`, so an open PR whose owning task sits
		// at `next` reads UNOWNED while a live worker owns it. Stamped BEFORE the status
		// write so a status failure still leaves the task bound to the session that
		// owns it — the reverse order would leave an in_progress row with no owner.
		if promotableStatus(status) {
			if _, err := s.runVaultCLI(
				ctx, vault, "task", "set", task, "status", "in_progress",
			); err != nil {
				return "", errors.Wrapf(ctx, err, "set status in_progress on task %q", task)
			}
			status = "in_progress"
		}
		action = OpenBindStamped
	}
	// The metrics append runs BEFORE the `running` write: a task that is already
	// bound and active must keep its metrics entry even when the running write fails.
	if _, err := s.runVaultCLI(
		ctx, vault, "task", "append-metrics-session", task, sessionID,
	); err != nil {
		return "", errors.Wrapf(ctx, err, "append metrics session to task %q", task)
	}
	// ⚠️ `running` is written only on an ACTIVE row, because that is the only row the
	// flagged tick's union admits: `unionRunning` keeps a running row only when
	// `status == "in_progress"` (pkg/flagged_rows_vaultapi.go:1049). On a held,
	// terminal or still-`next` row the write would be inert for the tick AND would
	// revive a stood-down subject in `subject_state` (pkg/subject_state.go:162-167).
	// So this closes the orphan for the rows the tick can actually see — measured
	// 2026-12-13: two `open_rows` rows lost at one daemon restart, neither reopened.
	if status != "in_progress" {
		return action, nil
	}
	// ⚠️ An explicit `running: false` is the page's wanted state (a pause) and
	// outranks this bind: a resume in flight must not write `running: true` back
	// over a pause written while the resume was in flight. The value is read fresh
	// here (after the metrics append) rather than from the tick's cached row,
	// because the pause can land between the tick's decision and this write.
	running, err := s.taskRunning(ctx, vault, task)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read running of task %q", task)
	}
	if runningSaysStopped(running) {
		return action, nil
	}
	if _, err := s.runVaultCLI(
		ctx, vault, "task", "set", task, "running", "true",
	); err != nil {
		return "", errors.Wrapf(ctx, err, "set running on task %q", task)
	}
	return action, nil
}

// bindForReply binds the spawned session to the task the spawn named and returns
// the reply's `bind` object, or nil when the spawn named no task (so the reply
// carries no `bind` key at all and nothing is written).
//
// A bind FAILURE is logged and reported as action "failed" rather than returned:
// the child is already live by the time this runs, so a bind error must not read
// to the caller as a failed spawn.
func (s *RosterToolServer) bindForReply(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
) map[string]any {
	if strings.TrimSpace(body.Task) == "" {
		return nil
	}
	action, err := s.bindSpawnedTask(ctx, body, sessionID, "")
	if err != nil {
		log.Printf(
			"WARNING: bind task %q to spawned session %s failed: %v",
			body.Task,
			sessionID,
			err,
		)
		return map[string]any{
			"action":     OpenBindFailed,
			"task":       body.Task,
			"session_id": sessionID,
			"error":      err.Error(),
		}
	}
	return map[string]any{
		"action":     action,
		"task":       body.Task,
		"session_id": sessionID,
	}
}

// taskClaudeSessionID reads the task's current `claude_session_id`, empty when the
// field is unset. It shells `vault-cli task get <task> claude_session_id`, which
// prints the bare value (or an empty line) and needs no parsing beyond a trim.
func (s *RosterToolServer) taskClaudeSessionID(
	ctx context.Context,
	vault string,
	task string,
) (string, error) {
	out, err := s.runVaultCLI(ctx, vault, "task", "get", task, "claude_session_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// taskStatus reads the task's current `status`, same shell-out and trim as
// taskClaudeSessionID.
func (s *RosterToolServer) taskStatus(
	ctx context.Context,
	vault string,
	task string,
) (string, error) {
	out, err := s.runVaultCLI(ctx, vault, "task", "get", task, "status")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// taskRunning reads the task's current `running` value, same shell-out and trim as
// taskStatus. An empty line means the key is absent.
func (s *RosterToolServer) taskRunning(
	ctx context.Context,
	vault string,
	task string,
) (string, error) {
	out, err := s.runVaultCLI(ctx, vault, "task", "get", task, "running")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// runningSaysStopped reports whether a `running` value is the explicit stand-down.
//
// It mirrors pageSaysNotRunning (pkg/open_park.go): `false`, `no` and `0` are a
// stop; absent, empty or unparseable is NOT — the field is written by the
// cutover, so reading absence as "stopped" would retire every pre-cutover row.
func runningSaysStopped(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "false", "no", "0":
		return true
	}
	return false
}

// promotableStatus reports whether a spawn may move this status to `in_progress`.
//
// ⚠️ `hold` is the operator's alone in BOTH directions and a terminal row must not
// be resurrected by a spawn, so neither is promoted. `next` (and its legacy `todo`
// alias) and `backlog` are the states a spawn legitimately starts from; an
// already-`in_progress` row is left as it is.
func promotableStatus(status string) bool {
	switch status {
	case "next", "todo", "backlog":
		return true
	}
	return false
}

// runVaultCLI runs one `vault-cli --vault <vault> …` as an argv, never a shell.
func (s *RosterToolServer) runVaultCLI(
	ctx context.Context,
	vault string,
	args ...string,
) ([]byte, error) {
	argv := append([]string{"--vault", vault}, args...)
	out, err := s.Runner.Run(ctx, "vault-cli", argv...)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "vault-cli %s", strings.Join(argv, " "))
	}
	return out, nil
}
