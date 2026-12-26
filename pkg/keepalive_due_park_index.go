// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strings"

	"github.com/bborbe/errors"
)

// DueParkIndex is one keepalive run's single read of the subject index.
//
// Both answers the due-park procedure needs — a task's status and its unresolved
// blockers — used to be their own download: the status reader listed every task
// per due row, and the blocker reader listed every task AND every goal per due
// row, so a run with N due rows paid 3N downloads. The chain was the daemon's
// largest allocator (2 579.64 MB of 4 892.57 MB in a 60 s window, 2026-12-12).
// One read per kind answers every due row instead.
//
// ⚠️ **The index is loaded once per run, never cached across runs.** A park watch
// is resumed or released on this answer, so a stale status could release a watch
// that has since reopened. `Run` loads a fresh index on every tick.
type DueParkIndex struct {
	// TaskRows is the unfiltered task projection this run read, in the compact
	// IndexRow shape (it carries blocked_by, which the blocker rule reads).
	TaskRows []IndexRow
	// GoalStatus maps vault+kind+lower(title) to status, for the blocker rule.
	GoalStatus map[string]string
	// Calls is how many ListAll calls this load issued, read from the client's
	// own transport counter rather than counted here — the count must describe the
	// HTTP calls, not the logical fetches this function believes it made.
	Calls int64
	// Counted reports whether the client exposed a transport counter at all. A
	// client that does not (a fixture, a hand-built literal) leaves Calls at 0,
	// and a run must report "not counted" rather than a false zero.
	Counted bool

	// taskStatusByTitle and taskStatusByKey are built once from TaskRows by
	// ensureTaskMaps and read by TaskStatus and Blockers. Without them every due
	// task rebuilt a map over every task row and re-scanned the list: measured
	// 2026-12-22 on the v0.585.0 300 s profile, DueParkIndex.Blockers 0.40 s +
	// TaskStatus 0.08 s of DueParkWatchProcedure.Run's 0.98 s.
	taskStatusByTitle map[string]taskStatusSummary
	taskStatusByKey   map[string]string
	// taskByTitle is the first row for a trimmed lower-case title, which is the
	// row Blockers reads its vault and blocked_by from.
	taskByTitle map[string]IndexRow
}

// taskStatusSummary is the per-title answer TaskStatus returns: the first
// non-terminal status wins, a terminal status is remembered only when no
// non-terminal row exists.
type taskStatusSummary struct {
	status   string
	terminal bool
}

// ensureTaskMaps builds the lookup maps once from TaskRows. A DueParkIndex built
// as a literal (tests, callers without LoadDueParkIndex) builds them lazily on
// first use.
func (i *DueParkIndex) ensureTaskMaps() {
	if i.taskStatusByTitle != nil {
		return
	}
	byTitle := make(map[string]taskStatusSummary, len(i.TaskRows))
	byKey := make(map[string]string, len(i.TaskRows))
	rowByTitle := make(map[string]IndexRow, len(i.TaskRows))
	for _, item := range i.TaskRows {
		title := strings.ToLower(item.Title)
		byKey[vaultSubjectKey(item.Vault, "task", title)] = item.Status
		want := strings.ToLower(strings.TrimSpace(item.Title))
		if _, seen := rowByTitle[want]; !seen {
			rowByTitle[want] = item
		}
		existing, ok := byTitle[want]
		if !ok {
			byTitle[want] = taskStatusSummary{status: item.Status, terminal: isTerminalTaskStatus(item.Status)}
			continue
		}
		if existing.terminal && !isTerminalTaskStatus(item.Status) {
			byTitle[want] = taskStatusSummary{status: item.Status}
			continue
		}
		if !existing.terminal {
			// First non-terminal row wins, matching the scan order.
			continue
		}
		// A later terminal row replaces the remembered terminal status, as the
		// original loop's `terminal = item.Status` did.
		byTitle[want] = taskStatusSummary{status: item.Status, terminal: true}
	}
	i.taskStatusByTitle = byTitle
	i.taskStatusByKey = byKey
	i.taskByTitle = rowByTitle
}

// listAllCallCounter is the transport counter HTTPVaultAPIClient carries.
type listAllCallCounter interface {
	ListAllCalls() int64
}

// listAllCalls reads the client's transport counter, if it has one.
func listAllCalls(client VaultAPIClient) (int64, bool) {
	counter, ok := client.(listAllCallCounter)
	if !ok {
		return 0, false
	}
	return counter.ListAllCalls(), true
}

// dueParkTaskFields is the fallback projection LoadDueParkIndex asks vault-api
// for when the shared index projection names a field the index does not serve:
// the fields TaskStatus and Blockers read (title, status, vault, blocked_by).
//
// ⚠️ Only the task list is projected: vault-api's goalTopicQuery refuses
// `fields` with 400 unknown_filter (it accepts only flag and status), so a goal
// projection would pay a refused request before falling back to the full list.
var dueParkTaskFields = []string{"title", "status", "vault", "blocked_by"}

// LoadDueParkIndex reads every kind the due-park procedure answers from, once.
//
// Two kinds, two downloads, whatever the due depth. The task list is read
// unfiltered because a blocker's status is asked of rows that are not themselves
// due, and the goal list because a blocker may name an open goal.
//
// The task read asks for VaultIndexFields("task") — the same field list the
// flagged tick, the session census and the close pass ask for — so the read
// cache serves it from the one unfiltered task list already downloaded per TTL
// instead of paying a separate 11.2 MB download (measured 2026-12-25 on the
// running index; 1.99 GB of the v0.597.4 1.7 h allocation profile). A vault-api
// that predates one of those fields answers 400 unknown_field and falls back to
// the narrow dueParkTaskFields projection.
func LoadDueParkIndex(
	ctx context.Context,
	client VaultAPIClient,
) (DueParkIndex, error) {
	if client == nil {
		return DueParkIndex{}, errors.New(ctx, "due-park index has no vault-api client")
	}
	before, counted := listAllCalls(client)
	tasks, err := loadDueParkTaskRows(ctx, client)
	if err != nil {
		return DueParkIndex{}, errors.Wrap(ctx, err, "list tasks failed")
	}
	goals, err := loadDueParkGoalRows(ctx, client)
	if err != nil {
		return DueParkIndex{}, errors.Wrap(ctx, err, "list goals failed")
	}
	after, _ := listAllCalls(client)
	index := DueParkIndex{
		TaskRows:   tasks,
		GoalStatus: statusIndexFromRows(goals, "goal"),
		Calls:      after - before,
		Counted:    counted,
	}
	index.ensureTaskMaps()
	return index, nil
}

// loadDueParkTaskRows reads the unfiltered task list the due-park index answers
// from. A client with the compact reader shares the flagged tick's compact
// IndexRow list (same path and projection, one download per TTL) instead of
// paying a separate full-row download through VaultReadCache. A client without
// it, and a vault-api that predates one of the shared index fields
// (ErrVaultAPIUnknownField), falls back exactly as before: the narrow
// dueParkTaskFields projection, projected onto IndexRow.
func loadDueParkTaskRows(ctx context.Context, client VaultAPIClient) ([]IndexRow, error) {
	if compact, ok := client.(indexFieldsAtReader); ok {
		rows, _, err := compact.ListIndexFieldsAt(ctx, "task", VaultIndexFields("task"))
		if err != nil && stderrors.Is(err, ErrVaultAPIUnknownField) {
			rows, _, err = compact.ListIndexFieldsAt(ctx, "task", dueParkTaskFields)
		}
		return rows, err
	}
	full, err := client.ListFields(ctx, "task", VaultIndexFields("task"))
	if err != nil && stderrors.Is(err, ErrVaultAPIUnknownField) {
		full, err = client.ListFields(ctx, "task", dueParkTaskFields)
	}
	return IndexRowsFromVaultRows(full), err
}

// loadDueParkGoalRows reads the goal list the blocker rule answers from. It
// uses the compact reader when the client has one (the same cached list the
// census and tick share); a client without it, or a vault-api that refuses the
// goal projection, falls back to the full ListAll list.
func loadDueParkGoalRows(ctx context.Context, client VaultAPIClient) ([]IndexRow, error) {
	if compact, ok := client.(indexFieldsAtReader); ok {
		rows, _, err := compact.ListIndexFieldsAt(ctx, "goal", VaultIndexFields("goal"))
		if err == nil {
			return rows, nil
		}
		if !stderrors.Is(err, ErrVaultAPIUnknownField) &&
			!stderrors.Is(err, ErrVaultAPIFilterUnsupported) {
			return nil, err
		}
	}
	goals, err := client.ListAll(ctx, "goal")
	if err != nil {
		return nil, err
	}
	return IndexRowsFromVaultRows(goals), nil
}

// TaskStatus answers a task's status from the index, with the rule the per-row
// reader applied: the first same-titled row that is NOT terminal answers its own
// status — a same-titled row in another vault is not terminal, and releasing on
// its behalf would drop a live watch — while a terminal row is remembered and a
// row the index does not carry answers "" (the resume then reports missing-row).
func (i DueParkIndex) TaskStatus(task string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(task))
	if i.taskStatusByTitle != nil {
		summary, ok := i.taskStatusByTitle[want]
		if !ok {
			return "", nil
		}
		return summary.status, nil
	}
	var terminal string
	matched := false
	for _, item := range i.TaskRows {
		if strings.ToLower(item.Title) != want {
			continue
		}
		matched = true
		if !isTerminalTaskStatus(item.Status) {
			return item.Status, nil
		}
		terminal = item.Status
	}
	if !matched {
		return "", nil
	}
	return terminal, nil
}

// Blockers answers a task's UNRESOLVED `blocked_by` entries from the index.
//
// ⚠️ **The rule is not restated here.** `openBlockersOf` is the single home of
// "is this blocker still open", so the tick and the keepalive cannot drift. A row
// the index does not carry answers no blockers: it cannot be proven gated, and
// answering "blocked" there would suppress a row on a read failure.
func (i DueParkIndex) Blockers(task string) ([]string, error) {
	want := strings.ToLower(strings.TrimSpace(task))
	tasks := i.taskStatusByKey
	var vault string
	var blockedBy []string
	found := false
	if i.taskByTitle != nil {
		row, ok := i.taskByTitle[want]
		if !ok {
			return nil, nil
		}
		vault, blockedBy, found = row.Vault, row.BlockedBy, true
	} else {
		tasks = make(map[string]string, len(i.TaskRows))
		for _, item := range i.TaskRows {
			tasks[vaultSubjectKey(item.Vault, "task", strings.ToLower(item.Title))] = item.Status
			if !found && strings.ToLower(item.Title) == want {
				vault = item.Vault
				blockedBy = item.BlockedBy
				found = true
			}
		}
		if !found {
			return nil, nil
		}
	}
	open := openBlockersOf(blockedBy, vault, "task", blockerStatus{tasks: tasks, goals: i.GoalStatus})
	names := make([]string, 0, len(open))
	for _, blocker := range open {
		names = append(names, wikilinkTitle(blocker))
	}
	return names, nil
}
