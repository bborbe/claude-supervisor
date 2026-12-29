// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// VaultAPITaskSource reads a vault's task rows from the local vault index
// instead of from `25 Tasks/`.
//
// It is the sweepgate package's TaskSource implementation, kept here because the
// import runs pkg → sweepgate: the HTTP client lives in this package, and
// sweepgate must not import it.
type VaultAPITaskSource struct {
	Client HTTPVaultAPIClient
}

// NewVaultAPITaskSource wires the index client into the sweep's task reader.
func NewVaultAPITaskSource(client HTTPVaultAPIClient) sweepgate.TaskSource {
	return &VaultAPITaskSource{Client: client}
}

// ListTasks returns every task row of the vault, shallow.
//
// The list endpoint is asked for ONE vault: unfiltered it serves 61,719 rows over
// 10 vaults (42 MB, 2.4–3.9 s warm), while the same question scoped to one vault
// is 10.5 MB in 0.19–0.77 s. A sweep that discarded nine tenths of the rows would
// be slower than the directory scan it replaces.
func (s *VaultAPITaskSource) ListTasks(
	ctx context.Context,
	vaultPath string,
) ([]sweepgate.Task, error) {
	vault, err := vaultNameFromPath(ctx, vaultPath)
	if err != nil {
		return nil, err
	}
	rows, err := s.Client.ListVaultFields(ctx, "task", vault, taskListFields)
	if err != nil {
		// An older vault-api that does not serve one of the projected fields
		// (400 unknown_field) gets the full vault list instead, so the sweep
		// tick keeps working against it. Any other failure (a timeout, a 5xx,
		// a transport error) stays an error.
		if !stderrors.Is(err, ErrVaultAPIUnknownField) {
			return nil, errors.Wrapf(ctx, err, "list tasks of vault %s", vault)
		}
		rows, err = s.Client.ListVault(ctx, "task", vault)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "list tasks of vault %s", vault)
		}
	}
	tasks := make([]sweepgate.Task, 0, len(rows))
	for _, row := range rows {
		tasks = append(tasks, sweepgate.TaskFromRow(taskRowFromAPIRow(row)))
	}
	// A task's log file, when one exists, is the change signal: the progress hash
	// is the log's dated entry body and the change instant is the log file's own
	// mtime. One directory listing covers the vault, so a row that carries the
	// body-derived fields still gets the log-backed signal without a page read.
	if err := ApplyTaskLogs(vaultPath, tasks); err != nil {
		return nil, errors.Wrapf(ctx, err, "read task logs of vault %s", vault)
	}
	return tasks, nil
}

// taskListFields is the projection ListTasks asks the index for: exactly the
// fields taskRowFromAPIRow reads. The unfiltered vault list carries every row
// field (19.9 MB for private-personal measured 2026-12-22) while this
// projection is 9.0 MB of the same rows — the sweep reads only these fields.
var taskListFields = []string{
	"id", "title", "path", "status", "phase", "flag", "flag_set_by",
	"role", "mode", "claude_session_id", "metrics_sessions", "goals",
	"blocked_by", "defer_date", "declared_wait", "progress_hash", "met",
	"updated_at",
}

// TaskByID returns one row's complete Task by the id its shallow row carries.
//
// found is always true on a nil error: the client reports a 404 as
// ErrVaultAPIUnavailable, deliberately, because a record the index cannot resolve
// is an incomplete index rather than a page that does not exist. A caller that
// read 404 as "not found" would skip the row silently.
//
// Every typed field comes from the shallow row the list projection served
// (`TaskFromRow`). The record endpoint is read for the body alone when the list
// row does not already carry the body-derived fields (`ProgressHash` and `Met`):
// a list row that carries them needs no page read.
//
// A task's log file, when one exists, is the change signal: the progress hash is
// the log's dated entry body and the change instant is the log file's own mtime,
// so a worker that logs to its log file no longer looks unchanged on its page.
func (s *VaultAPITaskSource) TaskByID(
	ctx context.Context,
	vaultPath string,
	shallow sweepgate.Task,
) (sweepgate.Task, bool, error) {
	vault, err := vaultNameFromPath(ctx, vaultPath)
	if err != nil {
		return sweepgate.Task{}, false, err
	}
	task := shallow
	if !shallow.BodyDerived {
		page, pageErr := s.Client.Page(ctx, "task", shallow.ID, vault)
		if pageErr != nil {
			return sweepgate.Task{}, false, pageErr
		}
		task.ProgressHash = sweepgate.ProgressHash(page.Body)
		task.Met = sweepgate.CheckboxCount(page.Body, "")
		task.BodyDerived = true
	}
	logContent, logMtime, hasLog, logErr := ReadTaskLogFile(vaultPath, shallow.Name)
	if logErr != nil {
		return sweepgate.Task{}, false, logErr
	}
	if hasLog {
		task.ProgressHash = sweepgate.LogProgressHash(logContent)
		if !logMtime.IsZero() {
			task.Mtime = logMtime
		}
	}
	return task, true, nil
}

// taskRowFromAPIRow maps one list row onto sweepgate's own row type.
//
// The mapping is explicit rather than a shared struct so a field the index
// renames fails to compile HERE, at the one place that knows both shapes —
// instead of decoding to a zero value and silently opening the wrong rows. That
// is the defect `docs/eligibility-predicate.md` records: a renamed field is not
// an error, it is a default.
func taskRowFromAPIRow(row VaultAPIRow) sweepgate.TaskRow {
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
		DeclaredWait:      derefString(row.DeclaredWait),
		ProgressHash:      derefString(row.ProgressHash),
		Met:               derefString(row.Met),
		// Complete only when the index served BOTH body-derived fields. One
		// without the other is a partial projection, and a row that claimed
		// completeness there would render a blank `met` and a stuck rule reading
		// an empty hash — the silent-wrong answer this flag exists to prevent.
		BodyDerived: row.ProgressHash != nil && row.Met != nil,
	}
	if row.UpdatedAt != nil {
		taskRow.Mtime = *row.UpdatedAt
	}
	return taskRow
}

// taskNameFromRow is the page's filename without `.md`.
//
// It comes from `path` rather than `title` because the filename is what the
// sweep keys on: a member name in `goals:` and a `blocked_by:` entry are both
// filenames. The two agreed on all 15,655 rows measured 2026-12-12, and the
// filename is the one that cannot drift.
func taskNameFromRow(row VaultAPIRow) string {
	if row.Path != "" {
		return strings.TrimSuffix(filepath.Base(row.Path), ".md")
	}
	return row.Title
}

// wikilinkNames reduces a list of frontmatter entries to the names they name.
//
// The list endpoint serves `goals` and `blocked_by` as the page wrote them —
// `[[Name]]` — so a raw comparison against a bare member name would match
// nothing and drop every row. sweepgate.WikilinkTarget is the same reduction the
// text parser applies, which is what keeps the two paths comparable.
func wikilinkNames(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := sweepgate.WikilinkTarget(entry); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// vaultNameFromPath derives the vault's registered name from its root path.
//
// It is a refusal rather than a default: an empty path would become "." and be
// sent as a vault name, which the index answers with a different vault's rows.
// Every caller here passes a configured vault root, so an empty one is a wiring
// defect, not a request for the default vault.
func vaultNameFromPath(ctx context.Context, vaultPath string) (string, error) {
	cleaned := strings.TrimSpace(vaultPath)
	if cleaned == "" {
		return "", errors.Wrapf(ctx, sweepgate.ErrNoTaskSource, "vault path is empty")
	}
	return filepath.Base(filepath.Clean(cleaned)), nil
}

// compile-time assertion: the index-backed reader satisfies the sweep's seam.
var _ sweepgate.TaskSource = (*VaultAPITaskSource)(nil)

// derefString reads an optional string the index may not serve.
//
// nil is "this index predates the field" and reads as empty, which is the same
// answer a page carrying no value gives. The distinction that matters is made by
// BodyDerived, not here.
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
