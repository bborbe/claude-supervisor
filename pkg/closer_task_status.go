// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
)

// TaskStatusRows reads the vault-api task rows a closer's anchored-task status
// lookup matches against.
//
// A read error answers nil rows: every link then resolves to "", which keeps the
// record an open gate rather than suppressing it — the fail-closed answer a
// missing page gave before the conversion. Callers read it ONCE per pass and hand
// the rows to TaskStatusFromCloserText for every record.
func TaskStatusRows(ctx context.Context, client VaultAPIClient) []VaultAPIRow {
	if client == nil {
		return nil
	}
	rows := closerstatus.LoggedRows(ctx, func(
		ctx context.Context,
		fields []string,
	) ([]closerstatus.Row, error) {
		apiRows, err := client.ListFields(ctx, "task", fields)
		if err != nil {
			return nil, err
		}
		out := make([]closerstatus.Row, 0, len(apiRows))
		for _, row := range apiRows {
			out = append(out, closerstatus.Row{
				Vault:  row.Vault,
				Path:   row.Path,
				Title:  row.Title,
				Status: row.Status,
			})
		}
		return out, nil
	})
	if rows == nil {
		return nil
	}
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, VaultAPIRow{
			Vault:  row.Vault,
			Path:   row.Path,
			Title:  row.Title,
			Status: row.Status,
		})
	}
	return out
}

// TaskStatusFromCloserText reads the status of the vault task a closer's `📌 Task:`
// link names, off the vault-api task rows.
//
// text is the closer text; rows is the task projection the caller read once
// (TaskStatusRows). Returns "" when there is no link or no row matches — an empty
// row set is a valid "unresolvable" answer, which keeps the record an open gate
// rather than suppressing it.
func TaskStatusFromCloserText(text string, rows []VaultAPIRow) string {
	converted := make([]closerstatus.Row, 0, len(rows))
	for _, row := range rows {
		converted = append(converted, closerstatus.Row{
			Vault:  row.Vault,
			Path:   row.Path,
			Title:  row.Title,
			Status: row.Status,
		})
	}
	return closerstatus.StatusFromText(text, converted)
}
