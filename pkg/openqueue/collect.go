// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// ErrRowsUnreadable marks a Collect failure that came from the vault-api rows
// read, so the CLI names the vault-api as the unreadable source rather than the
// approved queue.
var ErrRowsUnreadable = stderrors.New("vault-api rows unreadable")

// VaultRows is the typed vault-api projection one vault contributes to a
// collect run: every task row, every goal row, and every topic row with its
// declared `## Goals` members.
type VaultRows struct {
	Tasks  []pkg.VaultAPIRow
	Goals  []pkg.VaultAPIRow
	Topics []TopicMembers
}

// TopicMembers is one topic row's title and the members its `## Goals` section
// declares (vault-api's `/content` route parses the section).
type TopicMembers struct {
	Title   string
	Members []string
}

// RowReader reads one vault's typed rows. An error is an index outage and is
// returned, never read as an empty vault.
type RowReader func(ctx context.Context, vault string) (VaultRows, error)

// CollectDeps are the inputs of one collect run.
type CollectDeps struct {
	Today time.Time
	// Vault is the vault name the rows are read for. Empty resolves the vault
	// whose root owns the tasks dir (Inputs.VaultName).
	Vault string
	// Stderr receives the invalid-defer line.
	Stderr io.Writer
	// Inputs carries the row reader (Inputs.Rows), the vault-name resolver and
	// the approved queue. A nil Inputs.Rows is an unreadable source and fails the
	// collect.
	Inputs Inputs
}

// GuardEnv is the context one row's guards are evaluated against.
type GuardEnv struct {
	Today        time.Time
	AttentionDir string
	Name         string
	Index        *fleetboard.VaultIndex
	// Statuses maps a blocker's lowered task name (with or without `.md`) to its
	// status. A blocker absent from the map is unreadable and counts as unmet.
	Statuses     map[string]string
	Stderr       io.Writer
	Stopped      func(subject, branch string) bool
	DeclaredWait func(sid, stateDir string, now time.Time) (verdict, mechanism string, err error)
}

// Collect returns the ranked rows that passed the guards plus the skipped ones
// with their reasons. `Select` applies the flag gate afterwards.
func Collect(ctx context.Context, tasksDir string, deps CollectDeps) ([]Row, []Skipped, error) {
	payload, err := deps.Inputs.approved(ctx, tasksDir)
	if err != nil {
		return nil, nil, err
	}
	entries := payload.Rows
	attentionDir := deps.Inputs.attentionDir()
	absTasksDir, absErr := filepath.Abs(tasksDir)
	if absErr != nil {
		absTasksDir = tasksDir
	}
	vaultRoot := filepath.Dir(absTasksDir)
	vaultName := strings.TrimSpace(deps.Vault)
	if vaultName == "" {
		resolved, resolveErr := deps.Inputs.vaultName(ctx, vaultRoot)
		if resolveErr != nil {
			return nil, nil, errors.Wrapf(
				ctx, ErrRowsUnreadable, "resolve the vault owning %s: %v", vaultRoot, resolveErr,
			)
		}
		vaultName = resolved
	}
	if deps.Inputs.Rows == nil {
		return nil, nil, errors.Wrapf(
			ctx, ErrRowsUnreadable, "no vault-api row reader wired for vault %q", vaultName,
		)
	}
	vaultRows, err := deps.Inputs.Rows(ctx, vaultName)
	if err != nil {
		return nil, nil, errors.Wrapf(
			ctx, ErrRowsUnreadable, "vault-api rows for vault %q: %v", vaultName, err,
		)
	}
	rowByName := make(map[string]pkg.VaultAPIRow, len(vaultRows.Tasks))
	statuses := make(map[string]string, len(vaultRows.Tasks))
	for _, taskRow := range vaultRows.Tasks {
		name := rowName(taskRow)
		if name == "" {
			continue
		}
		rowByName[name] = taskRow
		statuses[strings.ToLower(name)] = taskRow.Status
		statuses[strings.ToLower(name)+".md"] = taskRow.Status
	}
	index := SubjectIndex(vaultRows)

	rows := make([]Row, 0, len(entries))
	skipped := make([]Skipped, 0)
	for _, entry := range entries {
		taskRow, found := rowByName[entry.Name]
		var rowPtr *pkg.VaultAPIRow
		if found {
			rowPtr = &taskRow
		}
		reason, guardErr := Guards(ctx, rowPtr, GuardEnv{
			Today:        deps.Today,
			AttentionDir: attentionDir,
			Name:         entry.Name,
			Index:        index,
			Statuses:     statuses,
			Stderr:       deps.Stderr,
			Stopped: func(subject, branch string) bool {
				return deps.Inputs.stopped(vaultRoot, subject, branch)
			},
			DeclaredWait: deps.Inputs.declaredWait,
		})
		if guardErr != nil {
			return nil, nil, guardErr
		}
		if reason != "" {
			skipped = append(skipped, Skipped{Name: entry.Name, Reason: reason})
			continue
		}
		rows = append(rows, Row{
			Name:       entry.Name,
			ApprovedAt: entry.ApprovedAt,
			AgeSeconds: entry.AgeSeconds,
			Manager:    entry.Manager,
			Flagged:    isFlagged(taskRow),
			Priority:   priorityOf(taskRow),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rankLess(rows[i], rows[j])
	})
	return rows, skipped, nil
}

// rankLess orders by priority ascending, then oldest approval first.
func rankLess(a, b Row) bool {
	pa, pb := NoPriority, NoPriority
	if a.Priority != nil {
		pa = *a.Priority
	}
	if b.Priority != nil {
		pb = *b.Priority
	}
	return pa < pb || (pa == pb && a.AgeSeconds > b.AgeSeconds)
}

// Guards returns the reason this row may not open, or "" when it may.
//
// A nil row is a task the vault-api projection does not hold — the same
// "unreadable task file" answer an unreadable page gave.
func Guards(ctx context.Context, row *pkg.VaultAPIRow, env GuardEnv) (string, error) {
	if row == nil {
		return "unreadable task file", nil
	}
	flagged := pkg.FlagAdmitsRow(*row)
	if row.Phase == "todo" && !flagged {
		return "waiting approval", nil
	}
	if pkg.IsStoppedRow(*row) {
		return "stopped", nil
	}
	if env.Name != "" && env.Index != nil && env.Stopped != nil &&
		stoppedSubjectOf(env.Name, env.Index, env.Stopped) && !flagged {
		return "subject stood down", nil
	}
	if HasBlockedBy(*row) {
		if env.Statuses == nil {
			return "blocked", nil
		}
		if BlockedByVerdict(*row, env.Statuses).Blocked {
			return "blocked", nil
		}
	}
	state, detail := deferStateOf(ctx, *row, env.Today)
	if state == string(pkg.DeferInvalid) {
		if env.Stderr != nil {
			fmt.Fprintf(env.Stderr, "open-queue: %s — treating as deferred\n", detail)
		}
	}
	if state == string(pkg.DeferDeferred) || state == string(pkg.DeferInvalid) {
		return "deferred", nil
	}
	return PriorWait(row, env.AttentionDir, env.Today, env.DeclaredWait)
}

// deferStateOf returns the row's defer state and the reason when invalid.
func deferStateOf(ctx context.Context, row pkg.VaultAPIRow, today time.Time) (string, string) {
	if row.DeferDateInvalid {
		// A non-empty defer_date vault-api could not parse: feed the raw value to
		// the defer-date parser so the reason line keeps its exact wording.
		state, _, err := pkg.DeferState(ctx, row.DeferDateRaw, today)
		if state == pkg.DeferInvalid && err != nil {
			return string(state), err.Error()
		}
		return string(pkg.DeferInvalid), fmt.Sprintf("defer_date %q is not a date", row.DeferDateRaw)
	}
	state, _, err := pkg.DeferState(ctx, row.DeferDateRaw, today)
	if state == pkg.DeferInvalid && err != nil {
		return string(state), err.Error()
	}
	return string(state), ""
}

// SubjectIndex builds the task→goal→topic links the subject-tier stand-down read
// needs, from the typed vault-api rows.
func SubjectIndex(rows VaultRows) *fleetboard.VaultIndex {
	taskOrder := []string{}
	taskTitles := map[string]string{}
	taskGoals := map[string][]string{}
	taskManagedBy := map[string]string{}
	for _, row := range rows.Tasks {
		name := rowName(row)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := taskTitles[key]; !exists {
			taskOrder = append(taskOrder, name)
		}
		taskTitles[key] = name
		if goals := trimAll(pkg.GoalNamesFromRow(row.Goals)); len(goals) > 0 {
			taskGoals[key] = goals
		}
		if owner := managedByOf(row); owner != "" {
			taskManagedBy[key] = owner
		}
	}
	goals := map[string]string{}
	goalsOrder := []string{}
	for _, row := range rows.Goals {
		name := rowName(row)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := goals[key]; !exists {
			goalsOrder = append(goalsOrder, name)
		}
		goals[key] = name
	}
	goalTopics := map[string][]string{}
	taskTopics := map[string][]string{}
	topicOrder := make([]string, 0, len(rows.Topics))
	for _, topic := range rows.Topics {
		topicOrder = append(topicOrder, topic.Title)
		for _, link := range topic.Members {
			key := strings.ToLower(strings.TrimSpace(link))
			if key == "" {
				continue
			}
			if _, ok := goals[key]; ok {
				goalTopics[key] = append(goalTopics[key], topic.Title)
			} else if _, ok := taskTitles[key]; ok {
				taskTopics[key] = append(taskTopics[key], topic.Title)
			} else {
				if _, exists := goals[key]; !exists {
					goalsOrder = append(goalsOrder, strings.TrimSpace(link))
				}
				goals[key] = strings.TrimSpace(link)
				goalTopics[key] = append(goalTopics[key], topic.Title)
			}
		}
	}
	return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
		Topics:        topicOrder,
		Goals:         goalsOrder,
		TaskTitles:    taskOrder,
		TaskGoals:     taskGoals,
		GoalTopics:    goalTopics,
		TaskManagedBy: taskManagedBy,
		TaskTopics:    taskTopics,
	})
}

// rowName is a row's page name: the path's file stem, falling back to Title.
func rowName(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		if stem := strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md"); stem != "" {
			return stem
		}
	}
	return strings.TrimSpace(row.Title)
}

// managedByOf returns the subject a task row's `managed_by` names.
func managedByOf(row pkg.VaultAPIRow) string {
	value := strings.TrimSpace(row.ManagedBy)
	if value == "" {
		return ""
	}
	if names := pkg.GoalNamesFromRow([]string{value}); len(names) > 0 {
		return names[0]
	}
	return strings.Trim(value, `"'`)
}

// trimAll trims every link.
func trimAll(links []string) []string {
	out := make([]string, len(links))
	for index, link := range links {
		out[index] = strings.TrimSpace(link)
	}
	return out
}

// stoppedSubjectOf reports whether any container the task belongs to is stood
// down: `managed_by` (both branches), its goals, the topics listing those goals,
// or a topic listing the task directly.
func stoppedSubjectOf(
	taskTitle string, index *fleetboard.VaultIndex, stopped func(subject, branch string) bool,
) bool {
	if managed, ok := index.ManagedByOf(taskTitle); ok && managed != "" {
		for _, branch := range []string{"goal", "topic"} {
			if stopped(managed, branch) {
				return true
			}
		}
	}
	for _, goal := range index.GoalsOf(taskTitle) {
		if stopped(goal, "goal") {
			return true
		}
		for _, topic := range index.TopicsOf(goal) {
			if stopped(topic, "topic") {
				return true
			}
		}
	}
	for _, topic := range index.TopicsOfTask(taskTitle) {
		if stopped(topic, "topic") {
			return true
		}
	}
	return false
}

// PriorWait reports whether the row's last session ended on a wait a new session
// cannot clear: `waiting-external` | `waiting-operator` | "".
func PriorWait(
	row *pkg.VaultAPIRow, attentionDir string, now time.Time,
	declaredWait func(sid, stateDir string, now time.Time) (verdict, mechanism string, err error),
) (string, error) {
	if row == nil {
		return "", nil
	}
	newestSID := ""
	var newest map[string]any
	closed := map[string]bool{}
	for _, sid := range sessionIDSet(*row) {
		record, done := newestStop(sid, attentionDir)
		for key := range done {
			closed[key] = true
		}
		if record != nil && (newest == nil || numberAt(record) > numberAt(newest)) {
			newestSID, newest = sid, record
		}
	}
	if newest == nil {
		return "", nil
	}
	if declaredWait != nil {
		verdict, mechanism, err := declaredWait(newestSID, attentionDir, time.Unix(now.Unix(), 0))
		if err != nil {
			return "", err
		}
		if verdict == declaredwait.VerdictDeclared && mechanism == declaredwait.MechanismExternal {
			return "waiting-external", nil
		}
	}
	if kind, _ := newest["kind"].(string); kind == "question" {
		if !closed[valueKey(newest["item_id"])] {
			return "waiting-operator", nil
		}
	}
	return "", nil
}

// numberAt returns the Stop record's ts as a float, 0 when unreadable.
func numberAt(record map[string]any) float64 {
	if value, ok := record["ts"].(float64); ok {
		return value
	}
	return 0
}

// valueKey normalises a JSON value into a set key.
func valueKey(value any) string {
	switch typed := value.(type) {
	case nil:
		return "\x00nil"
	case string:
		return "s:" + typed
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// newestStop returns the newest Stop record and the closed item ids of one
// session's event log. A missing or unreadable log is (nil, empty).
func newestStop(sessionID, attentionDir string) (map[string]any, map[string]bool) {
	closed := map[string]bool{}
	path := filepath.Join(attentionDir, sessionID+".events.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, closed
	}
	var newest map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record == nil {
			continue
		}
		event := record["event"]
		if event == nil && record["closed_by"] != nil {
			closed[valueKey(record["item_id"])] = true
			continue
		}
		eventName, ok := event.(string)
		if !ok || eventName != "Stop" {
			continue
		}
		ts, ok := record["ts"].(float64)
		if !ok {
			continue
		}
		if newest == nil || ts > numberAt(newest) {
			newest = record
		}
	}
	return newest, closed
}

// sessionIDSet returns the row's `claude_session_id` plus every
// `metrics_sessions` id, de-duplicated.
func sessionIDSet(row pkg.VaultAPIRow) []string {
	ids := []string{}
	if primary := strings.TrimSpace(row.SessionID); primary != "" {
		ids = append(ids, primary)
	}
	for _, sid := range row.MetricsSessions {
		trimmed := strings.TrimSpace(sid)
		if trimmed == "" || contains(ids, trimmed) {
			continue
		}
		ids = append(ids, trimmed)
	}
	return ids
}

// contains reports whether list carries want.
func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// HasBlockedBy reports whether the row declares any blocker, in either
// frontmatter shape: a list entry or the legacy scalar value.
func HasBlockedBy(row pkg.VaultAPIRow) bool {
	return len(row.BlockedBy) > 0 || row.BlockedByScalar
}

// priorityOf returns the row's priority as an int, or nil when absent. An
// explicit `priority: 0` is a value, not an absence, so presence comes from
// PrioritySet rather than from Priority != 0.
func priorityOf(row pkg.VaultAPIRow) *int {
	if !row.PrioritySet {
		return nil
	}
	value := row.Priority
	return &value
}

// isFlagged reports whether the row's flag admits it, provenance included.
func isFlagged(row pkg.VaultAPIRow) bool {
	return pkg.FlagAdmitsRow(row)
}
