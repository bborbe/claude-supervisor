// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// LivenessOracle serves the extended liveness oracle: every session's verdict
// as one of live / not-live / unknown / ambiguous / malformed, with the source
// the decision turned on.
//
// ⚠️ It is a SIBLING of `/api/1.0/liveness`, never a replacement. That route's
// verdicts are binary and live consumers are written against them; adding the
// three non-licensing states there would change what every existing consumer
// reads as "not live", which is the direction that authorises a resume. This
// route carries the richer answer and consumers move to it deliberately.
//
// A failure of a PRIMARY source is a 500, never a short list: an empty answer
// would read as "nothing is live". The heartbeat store is different — it is a
// source the oracle can say `unknown` about, so its failure is served as
// unreadable rather than hidden.
func LivenessOracle(
	registry pkg.SessionRegistry,
	supervisor pkg.Supervisor,
	heartbeats pkg.HeartbeatReader,
	psReader pkg.PsReader,
	cluster pkg.OracleClusterSource,
	transcript pkg.OracleTranscriptSource,
) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}

		children, err := supervisor.List(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		live, err := registry.Live(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}

		rowsReadable := true
		storeRows, err := heartbeats.Rows(ctx)
		if err != nil {
			// Degrade, never 500: an unreadable store is a fact the oracle can
			// report as `unknown`, and refusing the whole answer would hide every
			// session the other sources can still settle.
			log.Printf("WARNING: liveness oracle — the heartbeat store could not be "+
				"read, answering from the other sources: %v", err)
			rowsReadable = false
			storeRows = nil
		}
		rows := pkg.OracleRows(storeRows)

		oracleRegistry := pkg.OracleRegistry{
			Readable: true,
			Entries:  make(map[string]pkg.OracleEntry, len(live)),
		}
		var ids []string
		for _, entry := range live {
			alive := true
			oracleRegistry.Entries[entry.SessionID] = pkg.OracleEntry{Alive: &alive}
			ids = append(ids, entry.SessionID)
		}
		var storeLiveIDs []string
		for _, row := range rows {
			ids = append(ids, row.SessionID)
			if row.Live != nil && *row.Live {
				storeLiveIDs = append(storeLiveIDs, row.SessionID)
			}
		}
		for _, child := range children {
			ids = append(ids, child.ID)
		}

		// A caller that names its ids is answered for those ids only. The three
		// reads above still run — they are per-request anyway — but the verdict
		// computation and the serialisation become proportional to the request
		// rather than to the store's history. Measured 2026-12-11: one response
		// was 288 KB and 1 480 verdicts to answer a question about one session.
		if requested := sessionFilter(req); len(requested) > 0 {
			ids = requested
		}

		var reachable *bool
		if cluster != nil {
			reachable = cluster.Reachable(ctx)
		}

		// ⚠️ The process table is read ONCE per request and closed over as an
		// immutable value. Caching it on a shared source instead would be a data
		// race — net/http serves these handlers concurrently — and a failed read
		// would re-run `ps` once per session. A failed read is nil, which
		// HolderFromTable reports as unreadable, so the answer is `unknown`, never
		// `not-live`.
		var table pkg.PsTable
		if psReader != nil {
			read, err := psReader.Table(ctx)
			if err != nil {
				log.Printf("WARNING: liveness oracle — the process table could not be "+
					"read, so no live holder can be proven: %v", err)
			} else {
				table = read
			}
		}

		// ⚠️ The transcript tree is listed ONCE here and every id is answered from
		// that snapshot. A listing per id walked the whole tree once per session
		// and kept this endpoint from answering at all (2026-12-11: 194 handlers
		// parked in `readdir`, a 20 s curl got zero bytes).
		transcriptIdle := transcriptFunc(ctx, transcript)

		// A client that has gone gets no answer: the listing above stops on
		// cancellation, and computing verdicts nobody will read is the work this
		// check exists to skip.
		if ctx.Err() != nil {
			return
		}

		verdicts := pkg.OracleVerdicts(pkg.OracleRequest{
			SessionIDs:       ids,
			Rows:             rows,
			RowsReadable:     rowsReadable,
			Registry:         oracleRegistry,
			StoreLiveIDs:     storeLiveIDs,
			StoreReadable:    rowsReadable,
			ClusterReachable: reachable,
			Holder:           holderFunc(table),
			Transcript:       transcriptIdle,
		})
		writeJSON(resp, http.StatusOK, verdicts)
	})
}

// sessionFilter returns the session ids a caller asked about, or nil when it
// asked about none.
//
// ⚠️ Empty values are ignored rather than treated as ids: `?session=` alone is
// an unfiltered request, not a request for a session named "". Duplicates
// collapse, because a caller that repeats an id must not have that repeat
// counted as a second session.
//
// ⚠️ An unfiltered request is unchanged on purpose. The oracle is a sibling of
// `/api/1.0/liveness` and existing consumers read the full list; narrowing it
// would answer them a shorter set with no way to tell that from "not live".
func sessionFilter(req *http.Request) []string {
	values := req.URL.Query()["session"]
	if len(values) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		sid := strings.TrimSpace(value)
		if sid == "" {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = struct{}{}
		filtered = append(filtered, sid)
	}
	return filtered
}

// holderFunc closes over the request's process table and ONE index built from
// it.
//
// The table is captured by value and never written, so concurrent requests each
// hold their own and no synchronisation is needed. The index is what keeps the
// endpoint affordable: the oracle answers every id the store carries, and
// re-parsing the process table per id was 14.45 % of an 8 s profile plus most of
// its GC (2026-12-11).
func holderFunc(table pkg.PsTable) func(string) (pkg.OracleHolderState, string) {
	index := pkg.NewHolderIndex(table)
	return func(sid string) (pkg.OracleHolderState, string) {
		return index.Lookup(table, sid)
	}
}

// transcriptFunc takes the request's one transcript snapshot and adapts it to
// the per-id lookup. It is called once per request, never once per id.
func transcriptFunc(ctx context.Context, transcript pkg.OracleTranscriptSource) func(string) *time.Duration {
	if transcript == nil {
		return nil
	}
	snapshot := transcript.Snapshot(ctx)
	return snapshot.Idle
}
