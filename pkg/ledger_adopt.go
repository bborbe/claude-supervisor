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

// LedgerAdoptRow is the narrow slice of a spawn-ledger row the adopt tick and
// the heartbeat poster read.
//
// The adopt tick asks one question of the ledger: which LIVE worker rows name a
// spawner that is a manager and is not live. The heartbeat poster asks which
// headless rows are terminal. Together those need the session id, the role, the
// spawner, the status and the mode — nothing else. Decoding the whole LedgerRow
// pays for `result`, which is ~90 % of the wire body (measured 2026-12-19: 7.85
// MB of 8.66 MB), and for every other string, on a timer-driven read of the
// whole ledger.
type LedgerAdoptRow struct {
	SessionID string `json:"session_id"`
	// AgentID, Label, Cwd and SpawnedAt are the roster identity fields; the
	// roster reads the ledger through this same narrow decode so listing agents
	// no longer decodes every row's `result` payload.
	AgentID          string `json:"agent_id"`
	Label            string `json:"label"`
	Cwd              string `json:"cwd"`
	SpawnedAt        string `json:"spawned_at"`
	Role             string `json:"role"`
	SpawnerSessionID string `json:"spawner_session_id"`
	// ParentSessionID is the file ledger's legacy spelling of the spawn edge.
	// The Python helper reads `spawner_session_id` and falls back to this key.
	ParentSessionID string `json:"parent_session"`
	// Status is the spawn's outcome as the ledger records it; the heartbeat
	// poster reads its terminal values (`done`, `error`) to skip ended headless
	// sessions.
	Status string `json:"status"`
	// Mode is the spawn mode; only a headless terminal row ends a session.
	Mode string `json:"mode"`
}

// LedgerAdoptReader reads the ledger's adopt fields without decoding the whole
// row.
//
// It is an optional interface rather than a LedgerReader method, like
// LedgerIdentityReader: a reader that cannot serve it still works through Rows,
// and AdoptTick falls back to the full read rather than requiring it.
type LedgerAdoptReader interface {
	// AdoptRows returns one row per ledger row, in the ledger's order, with only
	// the adopt fields decoded. A nil slice means the read could not run.
	AdoptRows(ctx context.Context) ([]LedgerAdoptRow, error)
}

// ledgerAdoptPrealloc is the capacity the streaming read reserves up front.
//
// The ledger is append-only and the adopt body runs to roughly two thousand rows
// (measured 2026-12-19: 1 969 rows), so a nil slice doubles its way there. It is
// a CAPACITY, never a limit: a longer ledger still decodes, it just grows.
const ledgerAdoptPrealloc = 2048

// AdoptRows reads the ledger into the narrow adopt shape.
func (c *ledgerClient) AdoptRows(ctx context.Context) ([]LedgerAdoptRow, error) {
	return readLedgerAdoptRows(ctx, c.httpClient, c.baseURL, LedgerPath)
}

// AdoptRows serves the adopt tick from the snapshot while it is fresh, and takes
// the inner reader's narrow adopt read otherwise.
//
// The adopt tick receives the daemon's snapshot, not the raw client, so without
// this method it would fall back to Rows and refresh the full row set on every
// tick. When the snapshot is stale it takes the narrow read and leaves the
// snapshot untouched: updating the full rows would require decoding them, which
// is the cost this path exists to avoid.
func (s *ledgerSnapshot) AdoptRows(ctx context.Context) ([]LedgerAdoptRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded && s.ttl > 0 && s.now.Now().Time().Sub(s.takenAt) < s.ttl {
		return adoptRowsFromLedgerRows(s.rows), nil
	}
	if reader, ok := s.inner.(LedgerAdoptReader); ok {
		return reader.AdoptRows(ctx)
	}
	rows, err := s.refreshLocked(ctx)
	if err != nil {
		return nil, err
	}
	return adoptRowsFromLedgerRows(rows), nil
}

// adoptRowsFromLedgerRows narrows already-decoded rows to the adopt shape.
func adoptRowsFromLedgerRows(rows []LedgerRow) []LedgerAdoptRow {
	out := make([]LedgerAdoptRow, len(rows))
	for index := range rows {
		out[index] = LedgerAdoptRow{
			SessionID:        rows[index].SessionID,
			AgentID:          rows[index].AgentID,
			Label:            rows[index].Label,
			Cwd:              rows[index].Cwd,
			SpawnedAt:        rows[index].SpawnedAt,
			Role:             rows[index].Role,
			SpawnerSessionID: rows[index].SpawnerSessionID,
			ParentSessionID:  rows[index].ParentSessionID,
			Status:           rows[index].Status,
			Mode:             rows[index].Mode,
		}
	}
	return out
}

// readLedgerAdoptRows streams the ledger array one row at a time into the narrow
// adopt shape.
//
// The whole-array decode into LedgerRow copied every row's `result` payload and
// every string the adopt decision never reads, which was the daemon's largest
// allocation term on the adopt tick (measured 2026-12-19: AdoptTick -> Rows ->
// readJSONArray, 20 % of a 30 s profile with GC assists on the same stack). The
// narrow struct makes the decoder skip the other fields without allocating them;
// the row order is preserved and duplicates are NOT collapsed, so the result is
// the same row list Rows serves for the adopt decision.
//
// The error discipline is readJSONArray's, deliberately: only a 200 is a read,
// and a decode failure is "could not read it" rather than an empty list.
func readLedgerAdoptRows(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	path string,
) ([]LedgerAdoptRow, error) {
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

	rows := make([]LedgerAdoptRow, 0, ledgerAdoptPrealloc)
	for decoder.More() {
		var row LedgerAdoptRow
		if err := decoder.Decode(&row); err != nil {
			return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
		}
		rows = append(rows, row)
	}
	// Consume the closing bracket: a truncated body has to be an error, never a
	// short list that reads as a smaller fleet.
	if _, err := decoder.Token(); err != nil {
		return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	return rows, nil
}
