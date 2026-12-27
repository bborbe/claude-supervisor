// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// CachedOracleProbeSources returns sources whose one-shot reads are memoised for
// the caller's lifetime: the process table, the identity registry, the heartbeat
// list and the transcript snapshot are each read once and reused for every
// session id.
//
// It exists for the short-lived CLI invocations that answer many session ids in
// one process. `claude-wrapper round-readings` calls the in-process oracle once
// per session id; with the uncached sources each call ran `ps -A -o
// pid=,command=` (~0.09 s CPU), re-read the registry, re-fetched the 62 KB
// heartbeat list and re-snapshotted the transcript tree. Measured 2026-12-21 on
// a 159-row tracked set (166 session ids): 23.28 s CPU, of which 166 `ps` spawns
// were ~15 s and the per-id transcript glob ~3.3 s. A daemon already caches its
// own sources and does not need this.
//
// Only a successful read is cached: a failed read is retried on the next call, so
// a transient outage cannot pin an UNKNOWN verdict for the whole invocation.
func CachedOracleProbeSources(s OracleProbeSources) OracleProbeSources {
	if s.PS != nil {
		s.PS = &cachedPsReader{inner: s.PS}
	}
	if s.Registry != nil {
		s.Registry = &cachedSessionIdentityReader{inner: s.Registry}
	}
	if s.Heartbeats != nil {
		base := &cachedHeartbeatReader{inner: s.Heartbeats}
		// The per-id route is exposed ONLY when the inner reader serves it. A
		// wrapper that always implemented HeartbeatRowReader would turn a store
		// without the per-id route into `found=false, err=nil`, which the oracle
		// reads as "row missing" and which licenses ABSENT.
		if rowReader, ok := s.Heartbeats.(HeartbeatRowReader); ok {
			s.Heartbeats = &cachedHeartbeatRowReader{
				cachedHeartbeatReader: base,
				innerRow:              rowReader,
			}
		} else {
			s.Heartbeats = base
		}
	}
	if s.Transcript != nil {
		s.Transcript = CachedTranscriptSource(s.Transcript)
	}
	if s.Records != nil {
		s.Records = &cachedSessionRecordReader{inner: s.Records}
	}
	return s
}

// CachedTranscriptSource returns a transcript source whose snapshot is taken once
// and served for the caller's lifetime.
func CachedTranscriptSource(s OracleTranscriptSource) OracleTranscriptSource {
	if s == nil {
		return nil
	}
	return &cachedTranscriptSource{inner: s}
}

// cachedPsReader reads the process table once; a failed read is not cached.
type cachedPsReader struct {
	mu     sync.Mutex
	inner  PsReader
	loaded bool
	table  PsTable
}

func (r *cachedPsReader) Table(ctx context.Context) (PsTable, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		return r.table, nil
	}
	table, err := r.inner.Table(ctx)
	if err != nil {
		return nil, err
	}
	r.loaded = true
	r.table = table
	return table, nil
}

// cachedSessionIdentityReader reads the identity registry once; a failed read is
// not cached.
type cachedSessionIdentityReader struct {
	mu      sync.Mutex
	inner   SessionIdentityReader
	loaded  bool
	entries map[string]sessionidentity.Entry
}

func (r *cachedSessionIdentityReader) Read() (map[string]sessionidentity.Entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		return r.entries, true
	}
	entries, ok := r.inner.Read()
	if !ok {
		return entries, false
	}
	r.loaded = true
	r.entries = entries
	return entries, true
}

// cachedHeartbeatReader fetches the heartbeat list once. A failed read is not
// cached. It deliberately does NOT implement HeartbeatRowReader — see
// cachedHeartbeatRowReader.
type cachedHeartbeatReader struct {
	mu     sync.Mutex
	inner  HeartbeatReader
	loaded bool
	rows   []HeartbeatRow
}

func (r *cachedHeartbeatReader) Rows(ctx context.Context) ([]HeartbeatRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		return r.rows, nil
	}
	rows, err := r.inner.Rows(ctx)
	if err != nil {
		return nil, err
	}
	r.loaded = true
	r.rows = rows
	return rows, nil
}

// cachedHeartbeatRowReader is the cached heartbeat reader for an inner that also
// serves the per-id route; it implements HeartbeatRowReader and memoises the
// list-miss confirmations too.
type cachedHeartbeatRowReader struct {
	*cachedHeartbeatReader
	innerRow HeartbeatRowReader
	rowMu    sync.Mutex
	byID     map[string]heartbeatRowResult
}

type heartbeatRowResult struct {
	row   HeartbeatRow
	found bool
	err   error
}

func (r *cachedHeartbeatRowReader) Row(
	ctx context.Context,
	sessionID string,
) (HeartbeatRow, bool, error) {
	r.rowMu.Lock()
	defer r.rowMu.Unlock()
	if r.byID == nil {
		r.byID = map[string]heartbeatRowResult{}
	}
	if cached, seen := r.byID[sessionID]; seen {
		return cached.row, cached.found, cached.err
	}
	row, found, err := r.innerRow.Row(ctx, sessionID)
	if err == nil {
		r.byID[sessionID] = heartbeatRowResult{row: row, found: found, err: err}
	}
	return row, found, err
}

// cachedSessionRecordReader fetches the session-record list once. A failed read
// is not cached, so a transient outage cannot pin an UNKNOWN verdict for the
// whole invocation.
type cachedSessionRecordReader struct {
	mu     sync.Mutex
	inner  SessionRecordReader
	loaded bool
	rows   []SessionRecordLiveness
}

func (r *cachedSessionRecordReader) Records(ctx context.Context) ([]SessionRecordLiveness, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		return r.rows, nil
	}
	rows, err := r.inner.Records(ctx)
	if err != nil {
		return nil, err
	}
	r.loaded = true
	r.rows = rows
	return rows, nil
}

// cachedTranscriptSource takes one snapshot of the transcript tree and serves it
// for the whole invocation.
type cachedTranscriptSource struct {
	mu    sync.Mutex
	inner OracleTranscriptSource
	snap  OracleTranscriptSnapshot
	have  bool
}

func (s *cachedTranscriptSource) Snapshot(ctx context.Context) OracleTranscriptSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.have {
		return s.snap
	}
	snap := s.inner.Snapshot(ctx)
	if snap != nil {
		s.snap = snap
		s.have = true
	}
	return snap
}
