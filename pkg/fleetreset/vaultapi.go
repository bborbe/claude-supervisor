// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// VaultTaskLister is the vault-api seam: one vault's task rows, as the index
// serves them.
//
// Declared where it is used so a test fake needs only this one method.
type VaultTaskLister interface {
	ListVault(ctx context.Context, kind, vault string) ([]pkg.VaultAPIRow, error)
}

// VaultRef is one configured vault the strip reads and writes.
//
// Name is the vault's configured name, which is what vault-api scopes its list
// by and what vault-cli takes as `--vault`. An empty Name is refused at the
// write: a bare `--vault ""` would land on vault-cli's default vault.
type VaultRef struct {
	Name string
	Dir  string
}

// TaskRow is one task row the strip reads — the typed fields vault-api serves.
type TaskRow struct {
	Vault             string
	Name              string
	ID                string
	Status            string
	SessionID         string
	MetricsSessionIDs []string
}

// HasLinks reports whether the row carries any of LinkKeys.
func (row TaskRow) HasLinks() bool {
	return row.SessionID != "" || len(row.MetricsSessionIDs) > 0
}

// SessionIDs is the row's whole session id set: claude_session_id plus every
// metrics_sessions entry, in order, de-duplicated.
func (row TaskRow) SessionIDs() []string {
	out := make([]string, 0, 1+len(row.MetricsSessionIDs))
	seen := map[string]bool{}
	add := func(sid string) {
		sid = strings.TrimSpace(sid)
		if sid == "" || seen[sid] {
			return
		}
		seen[sid] = true
		out = append(out, sid)
	}
	add(row.SessionID)
	for _, sid := range row.MetricsSessionIDs {
		add(sid)
	}
	return out
}

// ScanTasks returns every task row of the named vaults, read through vault-api.
//
// An outage is an error, never an empty list: a strip that read an outage as
// "no tasks" would report a clean reset over a vault it never saw.
func ScanTasks(
	ctx context.Context,
	client VaultTaskLister,
	vaults []VaultRef,
) ([]TaskRow, error) {
	rows := make([]TaskRow, 0)
	for _, vault := range vaults {
		apiRows, err := client.ListVault(ctx, "task", vault.Name)
		if err != nil {
			return nil, err
		}
		vaultRows := make([]TaskRow, 0, len(apiRows))
		for _, apiRow := range apiRows {
			vaultRows = append(vaultRows, taskRowFromAPIRow(vault.Name, apiRow))
		}
		sort.SliceStable(vaultRows, func(i, j int) bool {
			return vaultRows[i].Name < vaultRows[j].Name
		})
		rows = append(rows, vaultRows...)
	}
	return rows, nil
}

// taskRowFromAPIRow maps one vault-api row onto the strip's typed row.
//
// The mapping is explicit so a renamed upstream field fails to compile here
// instead of decoding to a zero value and silently opening the wrong rows.
func taskRowFromAPIRow(vault string, row pkg.VaultAPIRow) TaskRow {
	name := row.Title
	if row.Path != "" {
		name = strings.TrimSuffix(filepath.Base(row.Path), ".md")
	}
	return TaskRow{
		Vault:             vault,
		Name:              name,
		ID:                row.ID,
		Status:            row.Status,
		SessionID:         row.SessionID,
		MetricsSessionIDs: row.MetricsSessions,
	}
}
