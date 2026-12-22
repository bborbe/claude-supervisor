// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"

	"github.com/bborbe/errors"
)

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

// ledgerTickProjectionQuery is the closed tick projection attention-controller
// serves (`?fields=` naming exactly the five fields isLedgerTickField decodes).
// It shrinks the tick's minute read from the ~8.6 MB whole array to a few
// hundred KB, so the scan no longer walks the `result` payloads it never reads.
const ledgerTickProjectionQuery = "?fields=session_id,label,status,spawned_at,ended_at"

// TickRows reads the ledger into the narrow tick shape, asking for the tick
// projection first and falling back to the whole array when the controller
// refuses the projection (a controller that predates it answers 400). Any other
// failure is returned as-is: a 500 or a network error would fail the fallback
// too, and retrying would only pay a second round trip.
func (c *ledgerClient) TickRows(ctx context.Context) ([]LedgerRow, error) {
	rows, status, err := readLedgerTickRows(
		ctx, c.httpClient, c.baseURL, LedgerPath+ledgerTickProjectionQuery,
	)
	if err == nil {
		return rows, nil
	}
	if status != http.StatusBadRequest {
		return nil, err
	}
	rows, _, err = readLedgerTickRows(ctx, c.httpClient, c.baseURL, LedgerPath)
	return rows, err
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

// readLedgerTickRows reads the ledger into the narrow tick shape, preserving
// order and duplicates. The error discipline is readJSONArray's: only a 200 is a
// read, and a decode failure is "could not read it" rather than an empty list.
//
// The body is read into a pooled buffer and scanned by scanLedgerTickRows, which
// skips the unknown fields (the `result` payload is ~90 % of the body) without
// the decoder's validation and allocation cost.
func readLedgerTickRows(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	path string,
) ([]LedgerRow, int, error) {
	if baseURL == "" {
		return nil, 0, errors.Errorf(ctx, "no attention-controller endpoint configured")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, 0, errors.Wrapf(ctx, err, "build %s request failed", path)
	}
	request.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(request)
	if err != nil {
		return nil, 0, errors.Wrapf(ctx, err, "read %s failed", path)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, errors.Errorf(ctx, "%s read answered %d", path, resp.StatusCode)
	}
	buf := takeLedgerTickBody()
	_, readErr := buf.ReadFrom(resp.Body)
	if readErr != nil {
		putLedgerTickBody(buf)
		return nil, resp.StatusCode, errors.Wrapf(ctx, readErr, "read %s failed", path)
	}
	rows, scanErr := scanLedgerTickRows(ctx, buf.Bytes())
	putLedgerTickBody(buf)
	if scanErr != nil {
		return nil, resp.StatusCode, errors.Wrapf(ctx, scanErr, "decode %s failed", path)
	}
	return rows, resp.StatusCode, nil
}
