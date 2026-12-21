// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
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
	buf, ok := ledgerTickBodyPool.Get().(*bytes.Buffer)
	if !ok {
		buf = &bytes.Buffer{}
	}
	buf.Reset()
	_, readErr := buf.ReadFrom(resp.Body)
	if readErr != nil {
		buf.Reset()
		ledgerTickBodyPool.Put(buf)
		return nil, errors.Wrapf(ctx, readErr, "read %s failed", path)
	}
	rows, scanErr := scanLedgerTickRows(ctx, buf.Bytes())
	buf.Reset()
	ledgerTickBodyPool.Put(buf)
	if scanErr != nil {
		return nil, errors.Wrapf(ctx, scanErr, "decode %s failed", path)
	}
	return rows, nil
}
