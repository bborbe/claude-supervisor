// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bborbe/errors"
)

// ReadOpenPage is the exported seam for callers outside this package.
//
// ⚠️ **It exists because `main.go` is `package main`.** The stood-down join's
// `sessionFor` closure lives there and cannot reach the unexported reader, so
// without this wrapper the eighth keep-alive leg could not be wired at all.
//
// ⚠️ **A candidate slug carries no vault, so the caller must search EVERY
// configured vault** — in the lister's own order, first hit wins. Searching one
// vault would make the leg report `none` forever on any fleet whose managers live
// in another, which is the silent-failure class this port keeps finding.
func ReadOpenPage(
	ctx context.Context,
	pages VaultScopedTaskLister,
	vault Vault,
	kind, name string,
) OpenPage {
	return readOpenPage(ctx, pages, vault, kind, name)
}

// readOpenPage reads the page an open row names.
//
// The page is resolved by TITLE through vault-api's vault-scoped list, so this
// process no longer carries a second definition of a vault page. The kind picks
// the endpoint, which is a stricter disambiguation than the folder order this
// replaces: a task lookup can only ever match a task.
//
// ⚠️ **Every kind's fields come from the list projection**, so this reader no
// longer calls the task record endpoint: vault-api serves `goal_loop`, `target`
// and `shipping` on `TaskItem` since v0.83.0, and `running_set` on it too, so a
// task's explicit `running: false` stays distinguishable from a page that never
// carried the key. Reading a task's fields off the projection before those fields
// existed would have silently dropped them.
//
// The surfaces validate a name before it reaches here; the guard is kept because
// a blank or path-bearing name must never become a lookup key.
func readOpenPage(
	ctx context.Context,
	pages VaultScopedTaskLister,
	vault Vault,
	kind, name string,
) OpenPage {
	if !validOpenPageName(name) {
		return OpenPage{}
	}
	if strings.TrimSpace(vault.Name) == "" {
		return OpenPage{ReadErr: errors.Errorf(ctx, "vault %q has no name", vault.Name)}
	}
	row, found, err := RowByTitle(ctx, pages, kind, vault.Name, name)
	if err != nil {
		// An outage is an error, never "no page": callers treat a read error as
		// "cannot tell" and fall back, while an empty page would read as a
		// considered absence.
		return OpenPage{ReadErr: err}
	}
	if !found {
		return OpenPage{}
	}
	pagePath := openPagePath(vault, row.Path)
	if kind != OpenKindTask {
		return OpenPage{Found: true, Path: pagePath, Fields: openPageFieldsFromRow(row)}
	}
	return OpenPage{Found: true, Path: pagePath, Fields: openPageFieldsFromTaskRow(row)}
}

// openPageFieldsFromFrontmatter renders a record's typed frontmatter as the
// scalar map the open decision reads.
//
// Only scalars survive, deliberately: every key the decision consults (`role`,
// `mode`, `goal_loop`, `target`, `shipping`, `claude_session_id`, `flag`,
// `flag_set_by`, `running`, `stopped`) is a scalar. A list or a map has no meaning
// to a `== "true"` test, and inventing a rendering for one would let a malformed
// page satisfy a check instead of failing it.
func openPageFieldsFromFrontmatter(frontmatter map[string]any) map[string]string {
	fields := make(map[string]string, len(frontmatter))
	for key, value := range frontmatter {
		if scalar, ok := frontmatterScalar(value); ok {
			fields[key] = scalar
		}
	}
	return fields
}

// frontmatterScalar renders one decoded YAML value as the string the previous
// line-based reader would have produced, reporting false for a non-scalar.
func frontmatterScalar(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		// JSON numbers decode as float64. An integral value must render without a
		// decimal point: `priority: 2` reads as "2", and "2.000000" would break every
		// exact comparison a caller makes on it.
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e15 {
			return strconv.FormatInt(int64(typed), 10), true
		}
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case nil:
		return "", false
	default:
		return "", false
	}
}

// openPageFieldsFromRow renders a goal's or topic's list projection as the same
// scalar map, so a caller cannot tell which route its fields arrived by.
//
// ⚠️ **`running` is set only when the page carries the key at all.** An absent
// `running` is not a stand-down: `explicitRunning` falls back to the legacy
// `stopped` pair and then to the markers, and writing "false" for a page that
// never carried the field would silently stand down every pre-cutover manager.
func openPageFieldsFromRow(row VaultAPIRow) map[string]string {
	fields := map[string]string{"flag": strconv.FormatBool(row.Flag)}
	setFieldIfPresent(fields, "flag_set_by", row.FlagSetBy)
	setFieldIfPresent(fields, "claude_session_id", row.SessionID)
	setFieldIfPresent(fields, "role", row.Role)
	setFieldIfPresent(fields, "mode", row.Mode)
	// `defer_date` is read by the park reader: without it a deferred goal or topic
	// no longer parks and opens early.
	setFieldIfPresent(fields, "defer_date", row.DeferDate)
	if row.RunningSet {
		fields["running"] = strconv.FormatBool(row.Running)
	}
	if row.Stopped {
		fields["stopped"] = "true"
	}
	return fields
}

// openPageFieldsFromTaskRow renders a task's list projection as the same scalar
// map a goal's or topic's row produces, plus the four task-only values the open
// decision and the park reader consult: `status`, `goal_loop`, `target` and
// `shipping`.
//
// The booleans are written only when true because every reader compares them to
// the string "true": an absent key and "false" are the same answer, and leaving
// the key out keeps the map the shape the frontmatter reader produced for a page
// that never declared the field.
func openPageFieldsFromTaskRow(row VaultAPIRow) map[string]string {
	fields := openPageFieldsFromRow(row)
	setFieldIfPresent(fields, "status", row.Status)
	if row.GoalLoop {
		fields["goal_loop"] = "true"
	}
	if row.Shipping {
		fields["shipping"] = "true"
	}
	setFieldIfPresent(fields, "target", row.Target)
	return fields
}

// setFieldIfPresent writes a non-blank value, leaving the key absent otherwise.
//
// Absent and empty are not the same answer to every consumer: `explicitRunning`
// distinguishes "the page decided nothing" from "the page decided false", so a
// key written as "" would land on the wrong side of that test.
func setFieldIfPresent(fields map[string]string, key, value string) {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		fields[key] = trimmed
	}
}

// RowByTitle resolves a page title to its row in ONE kind of ONE vault.
//
// The title is the only join available: a candidate slug carries no path, and a
// path-keyed lookup is the thing this conversion removes. An empty title or vault
// name is refused rather than looked up — a blank vault would list the default
// vault instead of the one meant, and a blank title would match nothing anyway.
//
// A nil client is an unreadable index, not "no rows": a daemon started without one
// must fail closed rather than report that no page carries the name.
//
// Exported because `pkg/managerfleet`'s census resolves its subject the same way;
// one resolver means the two readers cannot disagree on what "matches a title"
// means.
func RowByTitle(
	ctx context.Context,
	rows VaultTaskRows,
	kind, vaultName, title string,
) (VaultAPIRow, bool, error) {
	trimmedTitle := strings.TrimSpace(title)
	trimmedVault := strings.TrimSpace(vaultName)
	if trimmedTitle == "" || trimmedVault == "" {
		return VaultAPIRow{}, false, nil
	}
	if rows == nil {
		return VaultAPIRow{}, false, ErrVaultAPIUnavailable
	}
	list, err := rows.ListVault(ctx, kind, trimmedVault)
	if err != nil {
		return VaultAPIRow{}, false, errors.Wrapf(
			ctx, err, "list %s rows of vault %q", kind, trimmedVault,
		)
	}
	for _, row := range list {
		if strings.TrimSpace(row.Title) == trimmedTitle {
			return row, true, nil
		}
	}
	return VaultAPIRow{}, false, nil
}

// openPagePath turns the vault-relative path vault-api serves into the absolute
// path callers open.
//
// ⚠️ The record's `path` is relative to the vault root, and downstream readers hand
// it to a script that opens it — a relative path resolves against the daemon's cwd
// and the read silently fails. An already-absolute path is kept as-is.
func openPagePath(vault Vault, relative string) string {
	if relative == "" || filepath.IsAbs(relative) || strings.TrimSpace(vault.Path) == "" {
		return relative
	}
	return filepath.Join(vault.Path, relative)
}

// validOpenPageName reports whether a title may be used as a lookup key.
func validOpenPageName(name string) bool {
	if name == "" {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return !hasDotDotSegment(name)
}
