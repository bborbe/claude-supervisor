// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// IndexRow is the compact decoded form of the unfiltered index list read.
//
// The unfiltered all-vaults task projection is 33.7 MB of JSON for 72,522 rows.
// Decoded into VaultAPIRow (872 bytes per struct) it retained 118.89 MB of the
// v0.600.1 inuse heap at 19:46 under FlaggedTick.readRows -> ListFieldsAt, and
// that live heap is what GC marks every cycle. The index consumers
// (VaultAPIFlaggedRowsSource, the shared snapshot, sessioncensus anchors and
// fleetsessions.TaskIndexCache) read only the fourteen fields below, so the
// same payload decoded into this struct holds the same values at a fraction of
// the row footprint.
type IndexRow struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Vault      string   `json:"vault"`
	SessionID  string   `json:"claude_session_id"`
	Goals      []string `json:"goals"`
	DeferDate  string   `json:"defer_date"`
	Flag       bool     `json:"flag"`
	FlagSetBy  string   `json:"flag_set_by"`
	Role       string   `json:"role"`
	Mode       string   `json:"mode"`
	Running    bool     `json:"running"`
	RunningSet bool     `json:"running_set"`
	Path       string   `json:"path"`
}

// IndexRowsFromVaultRows projects full rows onto the compact index shape. It is
// the fallback for a client that cannot decode the compact form (a test fake or
// an older client) and for a caller whose rows arrived as VaultAPIRow.
func IndexRowsFromVaultRows(rows []VaultAPIRow) []IndexRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]IndexRow, len(rows))
	for i, row := range rows {
		out[i] = IndexRow{
			ID:         row.ID,
			Title:      row.Title,
			Status:     row.Status,
			Vault:      row.Vault,
			SessionID:  row.SessionID,
			Goals:      row.Goals,
			DeferDate:  row.DeferDate,
			Flag:       row.Flag,
			FlagSetBy:  row.FlagSetBy,
			Role:       row.Role,
			Mode:       row.Mode,
			Running:    row.Running,
			RunningSet: row.RunningSet,
			Path:       row.Path,
		}
	}
	return out
}

type indexRowsEntry struct {
	rows []IndexRow
	at   time.Time
}

// indexRowsReadCache memoises the compact unfiltered index lists for the read
// cache TTL, collapsing the two family ticks' reads of the same list into one
// download. Entries are keyed by base URL and path, like VaultReadCache.
var indexRowsReadCache = struct {
	sync.Mutex
	entries  map[string]indexRowsEntry
	inflight map[string]chan struct{}
}{entries: map[string]indexRowsEntry{}, inflight: map[string]chan struct{}{}}

// ListIndexFieldsAt returns the unfiltered list of kind decoded into IndexRow,
// plus the fetch's start instant.
//
// It is the compact sibling of ListFieldsAt: same path and projection, but the
// body decodes into IndexRow instead of VaultAPIRow and the result is cached in
// a compact cache rather than VaultReadCache (which holds full rows). A client
// without this method falls back to ListFieldsAt + IndexRowsFromVaultRows.
func (c HTTPVaultAPIClient) ListIndexFieldsAt(
	ctx context.Context,
	kind string,
	fields []string,
) ([]IndexRow, time.Time, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, time.Time{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	path := segment
	if len(fields) > 0 {
		path = segment + "?fields=" + strings.Join(fields, ",")
	}
	key := c.cacheKey(path)
	for {
		indexRowsReadCache.Lock()
		if entry, ok := indexRowsReadCache.entries[key]; ok && time.Since(entry.at) < VaultReadCacheTTL {
			rows, at := entry.rows, entry.at
			indexRowsReadCache.Unlock()
			return rows, at, nil
		}
		if ch, ok := indexRowsReadCache.inflight[key]; ok {
			indexRowsReadCache.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, time.Time{}, errors.Wrapf(ctx, ctx.Err(), "waiting for vault-api index read %s", key)
			}
		}
		ch := make(chan struct{})
		indexRowsReadCache.inflight[key] = ch
		indexRowsReadCache.Unlock()

		started := time.Now()
		rows, err := fetchListPayload[IndexRow](ctx, c, path)
		if err != nil && len(fields) > 0 &&
			(stderrors.Is(err, ErrVaultAPIFilterUnsupported) || stderrors.Is(err, ErrVaultAPIUnknownField)) {
			// Same rollout fallback as ListFieldsAt: a vault-api that refuses the
			// projection serves the unfiltered list, decoded into the same compact
			// shape.
			rows, err = fetchListPayload[IndexRow](ctx, c, segment)
		}

		indexRowsReadCache.Lock()
		if err == nil {
			indexRowsReadCache.entries[key] = indexRowsEntry{rows: rows, at: started}
		}
		delete(indexRowsReadCache.inflight, key)
		close(ch)
		indexRowsReadCache.Unlock()
		if err != nil {
			return nil, time.Time{}, err
		}
		return rows, started, nil
	}
}
