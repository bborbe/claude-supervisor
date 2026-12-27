// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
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
	SessionIDs   []string
	Rows         []OracleRow
	RowsReadable bool
	Registry     OracleRegistry
	// Records is the session-record store's list route.
	Records []OracleRecord
	// RecordsReadable is false when the session-record store could not be read.
	RecordsReadable  bool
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
		holderDetail := ""
		if req.Holder != nil {
			holder, holderDetail = req.Holder(sid)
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
			Records:          req.Records,
			RecordsReadable:  req.RecordsReadable,
			StoreLiveIDs:     req.StoreLiveIDs,
			StoreReadable:    req.StoreReadable,
			Holder:           holder,
			HolderDetail:     holderDetail,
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

// readOracleRecords reads the session-record store's list route for the oracle
// request. A nil reader or a failed read is reported as not-readable and logged
// — never as an empty list — so the oracle answers from the other sources
// instead of treating every session as having no record.
func readOracleRecords(
	ctx context.Context,
	records SessionRecordReader,
) ([]OracleRecord, bool) {
	if records == nil {
		return nil, false
	}
	read, err := records.Records(ctx)
	if err != nil {
		log.Printf("WARNING: liveness oracle — the session-record store could not "+
			"be read, answering from the other sources: %v", err)
		return nil, false
	}
	return OracleRecords(read), true
}

// oracleRequestIDs unions the ids the sources named, in the order the oracle
// has always listed them: the identity registry, the heartbeat rows, the
// session records, then the supervisor's children.
func oracleRequestIDs(
	live []RegistryEntry,
	rows []OracleRow,
	records []OracleRecord,
	children []Session,
) []string {
	ids := make([]string, 0, len(live)+len(rows)+len(records)+len(children))
	for _, entry := range live {
		ids = append(ids, entry.SessionID)
	}
	for _, row := range rows {
		ids = append(ids, row.SessionID)
	}
	for _, record := range records {
		ids = append(ids, record.SessionID)
	}
	for _, child := range children {
		ids = append(ids, child.ID)
	}
	return ids
}

// NewOracleRequest gathers the sources an oracle verdict needs, once per call,
// and returns the request plus the session ids the sources named. The handler
// calls this gather; the CLI's local fallback shares the verdict logic
// (`InProcessOracleVerdict`) rather than this gather.
//
// Ported from the gather inside `pkg/handler/liveness_oracle.go`'s HTTP closure;
// that caller applies its own `?session=` filter to the returned ids.
func NewOracleRequest(
	ctx context.Context,
	registry SessionRegistry,
	supervisor Supervisor,
	heartbeats HeartbeatReader,
	records SessionRecordReader,
	psReader PsReader,
	cluster OracleClusterSource,
	transcript OracleTranscriptSource,
) (OracleRequest, []string, error) {
	children, err := supervisor.List(ctx)
	if err != nil {
		return OracleRequest{}, nil, err
	}
	live, err := registry.Live(ctx)
	if err != nil {
		return OracleRequest{}, nil, err
	}
	rowsReadable := true
	storeRows, err := heartbeats.Rows(ctx)
	if err != nil {
		log.Printf("WARNING: liveness oracle — the heartbeat store could not be "+
			"read, answering from the other sources: %v", err)
		rowsReadable = false
		storeRows = nil
	}
	rows := OracleRows(storeRows)
	oracleRecords, recordsReadable := readOracleRecords(ctx, records)
	oracleRegistry := OracleRegistry{Readable: true, Entries: make(map[string]OracleEntry, len(live))}
	for _, entry := range live {
		alive := true
		pid := entry.PID
		oracleRegistry.Entries[entry.SessionID] = OracleEntry{Alive: &alive, PID: &pid}
	}
	var storeLiveIDs []string
	for _, row := range rows {
		if row.Live != nil && *row.Live {
			storeLiveIDs = append(storeLiveIDs, row.SessionID)
		}
	}
	ids := oracleRequestIDs(live, rows, oracleRecords, children)
	var reachable *bool
	if cluster != nil {
		reachable = cluster.Reachable(ctx)
	}
	var table PsTable
	if psReader != nil {
		read, err := psReader.Table(ctx)
		if err != nil {
			log.Printf("WARNING: liveness oracle — the process table could not be "+
				"read, so no live holder can be proven: %v", err)
		} else {
			table = read
		}
	}
	index := NewHolderIndex(table)
	holder := func(sid string) (OracleHolderState, string) {
		return index.Lookup(table, sid)
	}
	var transcriptIdle func(string) *time.Duration
	if transcript != nil {
		transcriptIdle = transcript.Snapshot(ctx).Idle
	}
	return OracleRequest{
		SessionIDs:       ids,
		Rows:             rows,
		RowsReadable:     rowsReadable,
		Registry:         oracleRegistry,
		Records:          oracleRecords,
		RecordsReadable:  recordsReadable,
		StoreLiveIDs:     storeLiveIDs,
		StoreReadable:    rowsReadable,
		ClusterReachable: reachable,
		Holder:           holder,
		Transcript:       transcriptIdle,
	}, ids, nil
}
