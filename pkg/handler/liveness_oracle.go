// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"log"
	"net/http"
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
	holder pkg.OracleHolderSource,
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

		var reachable *bool
		if cluster != nil {
			reachable = cluster.Reachable(ctx)
		}
		if holder != nil {
			holder.Refresh(ctx)
		}

		verdicts := pkg.OracleVerdicts(pkg.OracleRequest{
			SessionIDs:       ids,
			Rows:             rows,
			RowsReadable:     rowsReadable,
			Registry:         oracleRegistry,
			StoreLiveIDs:     storeLiveIDs,
			StoreReadable:    rowsReadable,
			ClusterReachable: reachable,
			Holder:           holderFunc(ctx, holder),
			Transcript:       transcriptFunc(ctx, transcript),
		})
		writeJSON(resp, http.StatusOK, verdicts)
	})
}

// holderFunc adapts an optional source to the request's per-id lookup.
//
// ⚠️ The request's context is threaded through, never context.Background(): a
// per-session lookup inside a request belongs to that request, and a background
// context would outlive a cancelled one.
func holderFunc(ctx context.Context, holder pkg.OracleHolderSource) func(string) (pkg.OracleHolderState, string) {
	if holder == nil {
		return nil
	}
	return func(sid string) (pkg.OracleHolderState, string) {
		return holder.Holder(ctx, sid)
	}
}

// transcriptFunc adapts an optional source to the request's per-id lookup.
func transcriptFunc(ctx context.Context, transcript pkg.OracleTranscriptSource) func(string) *time.Duration {
	if transcript == nil {
		return nil
	}
	return func(sid string) *time.Duration {
		return transcript.Idle(ctx, sid)
	}
}
