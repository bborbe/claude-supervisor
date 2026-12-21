// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bborbe/errors"
)

// ledgerTickRow is the narrow slice of a spawn-ledger row the flagged tick
// reads: the double-open guard (session_id, label, spawned_at, status) and the
// resume-delay measurement (ended_at).
type ledgerTickRow struct {
	SessionID string  `json:"session_id"`
	Label     string  `json:"label"`
	Status    string  `json:"status"`
	SpawnedAt string  `json:"spawned_at"`
	EndedAt   *string `json:"ended_at,omitempty"`
}

// LedgerTickReader reads the ledger's flagged-tick fields without decoding the
// whole row.
//
// It is an optional interface rather than a LedgerReader method, like
// LedgerAdoptReader: a reader that cannot serve it still works through Rows.
// Measured 2026-12-21 on the 300 s profile of v0.574.1: FlaggedTick.Run →
// ledgerRows → ledgerClient.Rows → readJSONArray was 0.17 s over three ticks,
// decoding every row's `result` payload the tick never reads.
type LedgerTickReader interface {
	// TickRows returns one row per ledger row, in the ledger's order, with only
	// the flagged-tick fields decoded. A nil slice means the read could not run.
	TickRows(ctx context.Context) ([]LedgerRow, error)
}

// ledgerTickPrealloc is the capacity the streaming read reserves up front; it
// is a capacity, never a limit.
const ledgerTickPrealloc = 2048

// TickRows reads the ledger into the narrow tick shape.
func (c *ledgerClient) TickRows(ctx context.Context) ([]LedgerRow, error) {
	return readLedgerTickRows(ctx, c.httpClient, c.baseURL, LedgerPath)
}

// TickRows serves the flagged tick from the snapshot while it is fresh and from
// the narrow read otherwise, leaving the full snapshot untouched.
func (s *ledgerSnapshot) TickRows(ctx context.Context) ([]LedgerRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded && s.ttl > 0 && s.now.Now().Time().Sub(s.takenAt) < s.ttl {
		return s.rows, nil
	}
	if reader, ok := s.inner.(LedgerTickReader); ok {
		return reader.TickRows(ctx)
	}
	return s.refreshLocked(ctx)
}

// readLedgerTickRows streams the ledger array one row at a time into the narrow
// tick shape, preserving order and duplicates. The error discipline is
// readJSONArray's: only a 200 is a read, and a decode failure is "could not
// read it" rather than an empty list.
func readLedgerTickRows(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	path string,
) ([]LedgerRow, error) {
	if baseURL == "" {
		return nil, errors.Errorf(ctx, "no attention-controller endpoint configured")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "build %s request failed", path)
	}
	request.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(request)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read %s failed", path)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf(ctx, "%s read answered %d", path, resp.StatusCode)
	}
	decoder := json.NewDecoder(resp.Body)
	opening, err := decoder.Token()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	if delim, ok := opening.(json.Delim); !ok || delim != '[' {
		return nil, errors.Errorf(ctx, "%s did not answer an array", path)
	}
	rows := make([]LedgerRow, 0, ledgerTickPrealloc)
	for decoder.More() {
		var narrow ledgerTickRow
		if err := decoder.Decode(&narrow); err != nil {
			return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
		}
		rows = append(rows, LedgerRow{
			SessionID: narrow.SessionID,
			Label:     narrow.Label,
			Status:    narrow.Status,
			SpawnedAt: narrow.SpawnedAt,
			EndedAt:   narrow.EndedAt,
		})
	}
	if _, err := decoder.Token(); err != nil {
		return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	return rows, nil
}
