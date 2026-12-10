// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"sort"
	"time"
)

// OracleVerdictResult is one session's oracle answer, as the endpoint serves it.
type OracleVerdictResult struct {
	SessionID string         `json:"session_id"`
	State     LivenessState  `json:"state"`
	Source    LivenessSource `json:"source"`
	Message   string         `json:"message"`
}

// OracleRequest is everything the endpoint gathered before deciding.
//
// The two per-session inputs are FUNCS rather than slices because both are
// per-id lookups (a process-table scan and a transcript stat) and the caller
// owns how expensive they are — the handler reads the process table ONCE per
// request and closes over it, which is what keeps an N-session listing from
// shelling out N times.
type OracleRequest struct {
	SessionIDs       []string
	Rows             []OracleRow
	RowsReadable     bool
	Registry         OracleRegistry
	StoreLiveIDs     []string
	StoreReadable    bool
	ClusterReachable *bool
	Holder           func(sid string) (OracleHolderState, string)
	Transcript       func(sid string) *time.Duration
}

// OracleVerdicts decides every requested session, in a stable order.
//
// ⚠️ The endpoint serves a verdict for EVERY id it was asked about, including
// the non-licensing ones. Dropping an `unknown` row would leave a reader with a
// shorter list and no way to tell "not live" from "not measured" — the exact
// distinction this port exists to preserve.
func OracleVerdicts(req OracleRequest) []OracleVerdictResult {
	ids := dedupeSorted(req.SessionIDs)
	out := make([]OracleVerdictResult, 0, len(ids))
	for _, sid := range ids {
		holder := OracleHolderNone
		if req.Holder != nil {
			holder, _ = req.Holder(sid)
		}
		var idle *time.Duration
		if req.Transcript != nil {
			idle = req.Transcript(sid)
		}
		verdict := OracleVerdict(OracleInput{
			SessionID:        sid,
			Rows:             req.Rows,
			Readable:         req.RowsReadable,
			Registry:         req.Registry,
			StoreLiveIDs:     req.StoreLiveIDs,
			StoreReadable:    req.StoreReadable,
			Holder:           holder,
			ClusterReachable: req.ClusterReachable,
			TranscriptIdle:   idle,
		})
		out = append(out, OracleVerdictResult{
			SessionID: sid,
			State:     verdict.State,
			Source:    verdict.Source,
			Message:   verdict.Message,
		})
	}
	return out
}

// dedupeSorted returns the ids, de-duplicated case-sensitively and sorted, so a
// caller can diff two reads of the endpoint.
func dedupeSorted(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
