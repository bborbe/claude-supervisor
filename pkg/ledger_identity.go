// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"expvar"
	"net/http"

	"github.com/bborbe/errors"
)

// spawnLedgerIdentityDecodes counts completed identity decodes — one increment
// per IdentityRows that actually decoded a body.
//
// It exists to make "the decode still runs once per check" falsifiable. A
// per-run cost bar alone cannot tell a cheaper decode from a cached one: a memo
// that keeps the last decoded slice also lowers the per-run figure, so the bar
// alone would pass on an implementation that left the per-check decode exactly
// where it was. Incremented only AFTER a successful decode, so a memo returns
// without charging and the count falls below the number of checks.
//
// Published at /debug/vars beside spawn_census_runs, for the same reason: both
// are ratios, and a ratio needs both halves observable.
var spawnLedgerIdentityDecodes = expvar.NewInt("spawn_ledger_identity_decodes")

// LedgerIdentity is the narrow slice of a spawn-ledger row the census reads.
//
// The census counts workers by session, role, mode, cwd and label — nothing else.
// Decoding the other ten fields of LedgerRow allocates strings no counter touches,
// and the ledger is read per spawn-cap check, so that waste is paid on the path
// that authorises every spawn. This type is the same list decoded into the fields
// that are actually used.
type LedgerIdentity struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
	Role      string `json:"role"`
	Mode      string `json:"mode"`
	Cwd       string `json:"cwd"`
	Label     string `json:"label"`
}

// LedgerIdentityReader reads the ledger's identity fields without decoding the
// whole row.
//
// It is a separate interface rather than a LedgerReader method because it is an
// optimisation, not a contract: a reader that cannot serve it must still be
// usable, and the census falls back to Rows when it cannot. It is deliberately
// NOT satisfied by LedgerSnapshotter — the census authorises a spawn and a cached
// negative there is the unbounded-cost error, so that caller reads fresh.
type LedgerIdentityReader interface {
	// IdentityRows returns one LedgerIdentity per ledger row, or a nil slice when
	// the read could not run. nil means "could not read it" here for the same
	// reason Rows says so: an empty list is a positive claim about the fleet.
	IdentityRows(ctx context.Context) ([]LedgerIdentity, error)
}

// LedgerIdentityPath is the ledger list URL with the identity projection asked
// for: the same row population, six fields per row.
//
// ⚠️ **The query string is load-bearing, and the server refuses anything else.**
// attention-controller answers the whole ~22 MB array when no `fields` is given
// (measured 2026-12-12: 9 019 rows, 22 180 604 bytes, of which `result` alone is
// 75.39 %), and answers 400 when the value is not exactly these six names — so a
// typo here is a loud failure rather than a silent fallback to the expensive body.
const LedgerIdentityPath = LedgerPath + "?fields=session_id,agent_id,role,mode,cwd,label"

// IdentityRows reads the ledger into the narrow identity shape.
//
// ⚠️ **It requests the projection, not the whole array.** The decode was already
// narrowed when this type was introduced, but the BODY was not: the server still
// sent every field and the caller still read them off the wire. Asking for six
// fields is what makes the narrow decode pay.
func (c *ledgerClient) IdentityRows(ctx context.Context) ([]LedgerIdentity, error) {
	rows, err := readLedgerIdentities(ctx, c.httpClient, c.baseURL, LedgerIdentityPath)
	if err != nil {
		return nil, err
	}
	spawnLedgerIdentityDecodes.Add(1)
	return rows, nil
}

// ledgerIdentityPrealloc is the capacity the streaming read reserves up front.
//
// The ledger is append-only and the identity body runs to roughly two thousand
// rows, so a nil slice doubles its way there — measured 2026-12-13, slice growth
// was 25 % of the whole check's allocation and the array was materialised a
// second time by collapseLedgerRows. Reserving once and collapsing as each row
// arrives removes both copies. It is a CAPACITY, never a limit: a longer ledger
// still decodes, it just grows.
const ledgerIdentityPrealloc = 2048

// readLedgerIdentities streams the ledger's identity array one row at a time.
//
// The whole-array decode grew []LedgerIdentity through repeated reallocation on
// the path that authorises every spawn. Walking the array with a token reader
// into a slice reserved once removes that growth.
//
// ⚠️ **It does NOT remove the caller's collapse.** readLedger still calls
// collapseLedgerRows on what this returns, because that call is also the
// fallback path's collapse — a reader that cannot serve IdentityRows hands back
// uncollapsed Rows. So the collapse below is a SECOND pass over an
// already-collapsed slice, not the elimination of one. It stays because it makes
// this function's output well-defined on its own; removing the caller's instead
// is a real follow-up (a full extra pass over ~1 800 rows per check), and this
// change did not do it.
//
// The error discipline is readJSONArray's, deliberately: only a 200 is a read,
// and a decode failure is "could not read it" rather than an empty list, because
// an empty list is a positive claim about the fleet.
func readLedgerIdentities(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	path string,
) ([]LedgerIdentity, error) {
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

	rows := make([]LedgerIdentity, 0, ledgerIdentityPrealloc)
	at := make(map[string]int, ledgerIdentityPrealloc)
	for decoder.More() {
		var row LedgerIdentity
		if err := decoder.Decode(&row); err != nil {
			return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
		}
		// The endpoint serves a LIST and a session that was spawned, stopped and
		// re-recorded appears more than once; the last row wins, exactly as
		// collapseLedgerRows decides it.
		if row.SessionID == "" {
			rows = append(rows, row)
			continue
		}
		if seen, ok := at[row.SessionID]; ok {
			rows[seen] = row
			continue
		}
		at[row.SessionID] = len(rows)
		rows = append(rows, row)
	}
	// Consume the closing bracket: a truncated body has to be an error, never a
	// short list that reads as a smaller fleet.
	if _, err := decoder.Token(); err != nil {
		return nil, errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	return rows, nil
}

// identitiesFromRows narrows already-decoded rows, for a reader that cannot serve
// IdentityRows itself.
func identitiesFromRows(rows []LedgerRow) []LedgerIdentity {
	identities := make([]LedgerIdentity, len(rows))
	for index := range rows {
		identities[index] = LedgerIdentity{
			SessionID: rows[index].SessionID,
			AgentID:   rows[index].AgentID,
			Role:      rows[index].Role,
			Mode:      rows[index].Mode,
			Cwd:       rows[index].Cwd,
			Label:     rows[index].Label,
		}
	}
	return identities
}
