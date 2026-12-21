// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
)

// roundReadingsReader adapts the vault-api client to roundreadings.Reader, so the
// readings read typed rows plus a page body and never open a page's frontmatter.
type roundReadingsReader struct {
	client pkg.VaultScopedTaskLister
	vault  pkg.Vault
	ids    map[string]string
}

// newRoundReadingsReader resolves the vault root the caller passed to its configured
// vault, so the list is scoped server-side to one vault.
func newRoundReadingsReader(
	ctx context.Context,
	client pkg.VaultScopedTaskLister,
	vaultLister pkg.VaultLister,
	vaultRoot string,
) (*roundReadingsReader, error) {
	vault, err := pkg.VaultForPath(ctx, vaultLister, vaultRoot)
	if err != nil {
		return nil, err
	}
	return &roundReadingsReader{client: client, vault: vault}, nil
}

// ListRows returns the vault's task rows. The page's file mtime is NOT filled in
// here: MTime stats it on demand for the rows ResolveTrackedByMember admits.
//
// ⚠️ The mtime is `os.Stat`ed, never taken from vault-api's `updated_at`: that field
// is the index-build stamp (every row of one vault shares a stamp from the same few
// seconds), so using it would make every page look modified at the same instant.
// Stat-ing every row of a 16,786-row vault up front cost 1.7 s wall to read the
// few dozen mtimes a round uses (measured 2026-12-21).
func (r *roundReadingsReader) ListRows(ctx context.Context) ([]roundreadings.SourceRow, error) {
	rows, err := r.client.ListVault(ctx, "task", r.vault.Name)
	if err != nil {
		return nil, err
	}
	r.ids = make(map[string]string, len(rows))
	out := make([]roundreadings.SourceRow, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSuffix(filepath.Base(row.Path), ".md")
		r.ids[name] = row.ID
		out = append(out, roundreadings.SourceRow{
			Name:      name,
			Status:    row.Status,
			Phase:     row.Phase,
			DeferDate: row.DeferDate,
			Session:   row.SessionID,
			Sessions:  sessionSet(row.SessionID, row.MetricsSessions),
			Goals:     row.Goals,
			BlockedBy: row.BlockedBy,
			Path:      row.Path,
		})
	}
	return out, nil
}

// MTime returns one row's page file mtime, stat-ed on demand.
func (r *roundReadingsReader) MTime(path string) float64 {
	return fileMTime(filepath.Join(r.vault.Path, path))
}

// Body returns one row's markdown body, resolved by name through the id map the last
// ListRows built.
func (r *roundReadingsReader) Body(ctx context.Context, name string) (string, error) {
	id, ok := r.ids[name]
	if !ok {
		return "", errors.Errorf(ctx, "no task row named %q", name)
	}
	page, err := r.client.Page(ctx, "task", id, r.vault.Name)
	if err != nil {
		return "", err
	}
	return page.Body, nil
}

// sessionSet is the row's WHOLE id set: `claude_session_id` plus every
// `metrics_sessions` id, de-duplicated. An empty id is not a session.
func sessionSet(sessionID string, metrics []string) []string {
	ids := make([]string, 0, 1+len(metrics))
	if sessionID != "" {
		ids = append(ids, sessionID)
	}
	for _, id := range metrics {
		if id == "" {
			continue
		}
		seen := false
		for _, existing := range ids {
			if existing == id {
				seen = true
				break
			}
		}
		if !seen {
			ids = append(ids, id)
		}
	}
	return ids
}

// fileMTime is the page's file mtime as the readings' float seconds, or 0 when the
// file cannot be stat-ed.
func fileMTime(path string) float64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return float64(info.ModTime().UnixNano()) / 1e9
}
