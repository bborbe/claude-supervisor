// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
)

// TaskStatusFromCloser returns the `status:` of the vault task this session
// anchored, read from its closer's `📌 Task:` link off the vault-api task rows,
// and whether one was found.
//
// An empty result with false is the Python's `None` — no anchor, or no row
// matches — which keeps the record an open gate rather than suppressing it.
//
// cfg.TaskStatusFetcher is the vault-api task projection seam; nil (or a read
// error, which LoggedRows answers with no rows) resolves every link to "not
// found" — fail-closed, never a fabricated status.
func TaskStatusFromCloser(ctx context.Context, cfg Config, rec Record) (string, bool, error) {
	blocks, err := assistantBlocksFor(ctx, cfg, rec)
	if err != nil {
		return "", false, err
	}
	if len(blocks) == 0 {
		return "", false, nil
	}
	if !closerstatus.HasTaskLink(blocks[len(blocks)-1]) {
		return "", false, nil
	}
	rows := closerstatus.LoggedRows(ctx, cfg.TaskStatusFetcher)
	status := closerstatus.StatusFromText(blocks[len(blocks)-1], rows)
	if status == "" {
		return "", false, nil
	}
	return status, true, nil
}

// assistantBlocksFor resolves the record's transcript and returns its assistant
// text blocks, oldest first. A record with no readable transcript yields none.
func assistantBlocksFor(ctx context.Context, cfg Config, rec Record) ([]string, error) {
	path, err := TranscriptPath(ctx, cfg, rec.SessionID)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil
	}
	return assistantBlocks(ctx, path)
}
