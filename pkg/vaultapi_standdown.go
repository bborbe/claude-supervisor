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

// StanddownRow is the projection the stand-down check reads off a page row.
//
// It is deliberately not VaultAPIRow: that struct is 872 bytes across 53 fields,
// and decoding the unfiltered task list (69,318 rows, measured 2026-12-22) into
// it allocates 328 MB per read against 33 MB for these few fields. That decode
// was the adopt tick's whole allocation, paid on every tick.
type StanddownRow struct {
	Title      string `json:"title"`
	Path       string `json:"path"`
	Vault      string `json:"vault"`
	Running    bool   `json:"running"`
	RunningSet bool   `json:"running_set"`
	Flag       bool   `json:"flag"`
	FlagSetBy  string `json:"flag_set_by"`
	Status     string `json:"status"`
	DeferDate  string `json:"defer_date"`
}

// StanddownRowLister is the optional half of a page lister that reads every row
// of one kind across every vault, narrowed to the stand-down fields.
type StanddownRowLister interface {
	ListStanddownRows(ctx context.Context, kind string) ([]StanddownRow, error)
}

// standdownRowFields is the projection the task-kind stand-down read asks
// vault-api for.
//
// `/goals` and `/topics` refuse any parameter other than flag and status
// (goalTopicQuery answers 400 unknown_filter), so those two kinds are read
// unfiltered and decoded into StanddownRow — the decode ignores the fields it
// does not name, and both lists are small (measured 2026-12-22: goals 355 KB,
// topics 20 KB against 29.7 MB for the projected task list).
var standdownRowFields = []string{
	"title", "path", "vault", "running", "running_set", "flag", "flag_set_by", "status", "defer_date",
}

// ListStanddownRows returns every row of one kind, narrowed to the fields the
// stand-down check reads.
//
// It replaces the per-vault ListVault loop the adopt tick ran to find one
// subject's page: ListVault decodes whole rows for every vault and, because the
// 45 s read-cache TTL is shorter than the 2-minute adopt tick, paid the cold
// download on every tick — 1,017.44 MB of (*FileSubjectReader).subjectPage in
// the 150 s alloc_space profile on pid 30563 (2026-12-21).
func (c HTTPVaultAPIClient) ListStanddownRows(
	ctx context.Context,
	kind string,
) ([]StanddownRow, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	path := segment
	if kind == OpenKindTask {
		path = segment + "?fields=" + strings.Join(standdownRowFields, ",")
	}
	rows, err := c.fetchStanddownRows(ctx, path)
	if err != nil {
		// An older vault-api that does not serve one of the projected fields
		// (400 unknown_field) gets the unfiltered list instead, so the stand-down
		// check keeps working against it. Any other failure (a timeout, a 5xx, a
		// transport error) stays an error.
		if kind != OpenKindTask || !stderrors.Is(err, ErrVaultAPIUnknownField) {
			return nil, err
		}
		return c.fetchStanddownRows(ctx, segment)
	}
	return rows, nil
}

// fetchStanddownRows performs one stand-down row-list GET and decodes its items.
func (c HTTPVaultAPIClient) fetchStanddownRows(
	ctx context.Context,
	path string,
) ([]StanddownRow, error) {
	var payload struct {
		Items []StanddownRow `json:"items"`
	}
	if err := c.get(ctx, path, &payload); err != nil {
		return nil, err
	}
	if payload.Items == nil {
		return []StanddownRow{}, nil
	}
	return payload.Items, nil
}
