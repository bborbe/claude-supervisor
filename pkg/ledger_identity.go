// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "context"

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
	var rows []LedgerIdentity
	if err := readJSONArray(ctx, c.httpClient, c.baseURL, LedgerIdentityPath, &rows); err != nil {
		return nil, err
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
