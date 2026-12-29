// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// sweepgateTaskSource feeds the sweep classifier from the vault-api seam the
// rest of manager-predispatch already reads through (VaultAPIClient).
//
// It is the adapter that lets the bucket writer classify on demand for ANY
// subject — including a takeover goal the sweep gate does not watch and has no
// rows file for — with the same vault-api task source the daemon tick uses.
type sweepgateTaskSource struct {
	client VaultAPI
}

// ListTasks returns every task row of the vault, shallow.
func (s *sweepgateTaskSource) ListTasks(
	ctx context.Context,
	vaultPath string,
) ([]sweepgate.Task, error) {
	vault := vaultNameOf(vaultPath)
	rows, err := s.client.ListVault(ctx, "task", vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list tasks of vault %s", vault)
	}
	tasks := make([]sweepgate.Task, 0, len(rows))
	for _, row := range rows {
		tasks = append(tasks, sweepgate.TaskFromRow(taskRowFromVaultAPIRow(row)))
	}
	// A task's log file, when one exists, is the change signal — the same rule
	// the daemon's own task source applies, so a BodyDerived list row (which
	// ResolveTracked never sends to TaskByID) still carries the log-backed hash
	// and mtime.
	if err := pkg.ApplyTaskLogs(vaultPath, tasks); err != nil {
		return nil, errors.Wrapf(ctx, err, "read task logs of vault %s", vault)
	}
	return tasks, nil
}

// TaskByID returns one row's complete Task, reading the page for the two
// body-derived fields.
//
// A task's log file, when one exists, is the change signal: the progress hash is
// the log's dated entry body and the change instant is the log file's own mtime.
func (s *sweepgateTaskSource) TaskByID(
	ctx context.Context,
	vaultPath string,
	shallow sweepgate.Task,
) (sweepgate.Task, bool, error) {
	page, err := s.client.Page(ctx, "task", shallow.ID, vaultNameOf(vaultPath))
	if err != nil {
		return sweepgate.Task{}, false, errors.Wrapf(ctx, err, "read task %s", shallow.Name)
	}
	task := shallow
	task.ProgressHash = sweepgate.ProgressHash(page.Body)
	task.Met = sweepgate.CheckboxCount(page.Body, "")
	task.BodyDerived = true
	logContent, logMtime, hasLog, logErr := pkg.ReadTaskLogFile(vaultPath, shallow.Name)
	if logErr != nil {
		return sweepgate.Task{}, false, errors.Wrapf(ctx, logErr, "read log of task %s", shallow.Name)
	}
	if hasLog {
		task.ProgressHash = sweepgate.LogProgressHash(logContent)
		if !logMtime.IsZero() {
			task.Mtime = logMtime
		}
	}
	return task, true, nil
}

// taskRowFromVaultAPIRow maps a vault-api row onto sweepgate's row type.
//
// It mirrors pkg's own taskRowFromAPIRow so the on-demand classification reads
// the same fields the daemon tick reads.
func taskRowFromVaultAPIRow(row pkg.VaultAPIRow) sweepgate.TaskRow {
	taskRow := sweepgate.TaskRow{
		ID:                row.ID,
		Name:              taskNameFromRow(row),
		Status:            row.Status,
		Phase:             row.Phase,
		Flag:              row.Flag,
		FlagSetBy:         row.FlagSetBy,
		Role:              row.Role,
		Mode:              row.Mode,
		Session:           row.SessionID,
		MetricsSessionIDs: row.MetricsSessions,
		Goals:             wikilinkNames(row.Goals),
		BlockedBy:         wikilinkNames(row.BlockedBy),
		DeferDate:         row.DeferDate,
		DeclaredWait:      derefStringValue(row.DeclaredWait),
		ProgressHash:      derefStringValue(row.ProgressHash),
		Met:               derefStringValue(row.Met),
		BodyDerived:       row.ProgressHash != nil && row.Met != nil,
	}
	if row.UpdatedAt != nil {
		taskRow.Mtime = *row.UpdatedAt
	}
	return taskRow
}

func wikilinkNames(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := sweepgate.WikilinkTarget(entry); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func derefStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// sweepgateSubjectSource answers which subjects a vault declares, from the same
// vault-api seam.
type sweepgateSubjectSource struct {
	client VaultAPI
	now    libtime.CurrentDateTimeGetter
}

// ListSubjects returns every page name of one kind, without its `.md`.
func (s *sweepgateSubjectSource) ListSubjects(
	ctx context.Context,
	vaultPath, kind string,
) ([]string, error) {
	vault := vaultNameOf(vaultPath)
	rows, err := s.client.ListVault(ctx, kind, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list %ss of vault %s", kind, vault)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if name := taskNameFromRow(row); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// Page returns one goal or topic page as the typed document the classifier
// reads. The vault-api seam carries the page body, its topic members and the
// row's typed fields; the row lookup is the same listing read ListSubjects uses.
func (s *sweepgateSubjectSource) Page(
	ctx context.Context,
	vaultPath, relPath string,
) (sweepgate.PageDocument, bool, error) {
	kind, id, ok := sweepgateSubjectKindAndName(relPath)
	if !ok {
		return sweepgate.PageDocument{}, false,
			errors.Errorf(ctx, "not a goal or topic page: %q", relPath)
	}
	vault := vaultNameOf(vaultPath)
	page, err := s.client.Page(ctx, kind, id, vault)
	if err != nil {
		return sweepgate.PageDocument{}, false, errors.Wrapf(ctx, err, "read page %q", relPath)
	}
	doc := sweepgate.PageDocument{Body: page.Body, Members: page.Members}
	rows, listErr := s.client.ListVault(ctx, kind, vault)
	if listErr != nil {
		return sweepgate.PageDocument{}, false, errors.Wrapf(ctx, listErr, "list %ss of vault %s", kind, vault)
	}
	for _, row := range rows {
		if taskNameFromRow(row) != id && row.Title != id {
			continue
		}
		doc.Status = row.Status
		doc.Running = row.Running
		doc.RunningSet = row.RunningSet
		doc.QuietCheckExempt = row.QuietCheckExempt
		doc.OperatorFlagged = pkg.FlagLiftsStandDown(
			row.Status, row.Flag, row.FlagSetBy, row.DeferDate, s.now.Now().Time())
		break
	}
	return doc, true, nil
}

func sweepgateSubjectKindAndName(relPath string) (kind, id string, ok bool) {
	// The page id is the name WITHOUT its `.md` suffix: the content route is
	// addressed `/topics/<id>/content` and the row lookup keys on the bare name,
	// so keeping the suffix would request `/topics/<name>.md/content` and match no
	// row. Trim exactly one suffix, so a page whose name ends in `.md` keeps it.
	clean := strings.TrimSuffix(relPath, ".md")
	for _, candidate := range []struct{ dir, kind string }{
		{"23 Topics/", sweepgate.SubjectKindTopic},
		{"24 Goals/", sweepgate.SubjectKindGoal},
	} {
		if strings.HasPrefix(clean, candidate.dir) && len(clean) > len(candidate.dir) {
			return candidate.kind, clean[len(candidate.dir):], true
		}
	}
	return "", "", false
}
