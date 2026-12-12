// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
)

// DefaultLedgerSnapshotTTL bounds how stale a snapshot-served ledger read may be.
//
// Five seconds is chosen against the slowest consumer's tolerance, not the
// fastest one's. The heartbeat stamps every 30 s and the roster is polled, so a
// five-second-old row costs at most one heartbeat round of overcount and never
// moves a listing by more than a poll. The reads that cannot take ANY staleness —
// the spawn-cap census, which authorises a spawn, and the command paths that
// resolve one session — are deliberately left on the raw reader.
const DefaultLedgerSnapshotTTL = 5 * time.Second

// LedgerSnapshotter is a LedgerReader whose Rows are served from a TTL-bounded
// snapshot instead of decoding the whole array on every call.
//
// It exists because the ledger has eleven independent call sites and several are
// hot: the board endpoint and the roster both read it per request, so the same
// megabyte body was decoded hundreds of times in one 150 s window. The snapshot
// keeps the wire read where it belongs — at most once per TTL — and leaves the
// freshness decision with each caller.
type LedgerSnapshotter interface {
	LedgerReader
	// Refresh decodes now and replaces the snapshot, returning its rows.
	//
	// A caller that must see a row written inside the last TTL calls this rather
	// than Rows. The flagged tick's double-open guard is the one such reader: a
	// spawn it misses reopens a row that is already running.
	Refresh(ctx context.Context) ([]LedgerRow, error)
}

// NewLedgerSnapshot wraps inner so Rows is served from a snapshot at most ttl old.
//
// A ttl of zero or less disables caching entirely and every Rows call decodes, so
// a caller that cannot accept staleness can still take this wrapper rather than
// branch on which reader it holds.
func NewLedgerSnapshot(
	inner LedgerReader,
	ttl time.Duration,
	now libtime.CurrentDateTimeGetter,
) LedgerSnapshotter {
	if now == nil {
		now = libtime.NewCurrentDateTime()
	}
	return &ledgerSnapshot{inner: inner, ttl: ttl, now: now}
}

type ledgerSnapshot struct {
	inner LedgerReader
	ttl   time.Duration
	now   libtime.CurrentDateTimeGetter

	mu      sync.Mutex
	rows    []LedgerRow
	takenAt time.Time
	loaded  bool
}

// Rows serves the snapshot while it is younger than the TTL, and decodes otherwise.
//
// The mutex is held across the decode on purpose: the whole point is that N
// concurrent callers produce ONE read, and a local store's round trip is the cost
// this type exists to pay once. A caller that would rather not wait reads the raw
// client instead.
func (s *ledgerSnapshot) Rows(ctx context.Context) ([]LedgerRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded && s.ttl > 0 && s.now.Now().Time().Sub(s.takenAt) < s.ttl {
		return s.rows, nil
	}
	return s.refreshLocked(ctx)
}

// Refresh decodes now, replacing the snapshot whatever its age.
func (s *ledgerSnapshot) Refresh(ctx context.Context) ([]LedgerRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLocked(ctx)
}

func (s *ledgerSnapshot) refreshLocked(ctx context.Context) ([]LedgerRow, error) {
	rows, err := s.inner.Rows(ctx)
	if err != nil {
		// A failed read does NOT overwrite the snapshot. The rows already held are
		// stale by definition, and serving a slightly older list beats turning a
		// transient store failure into a caller's empty fleet — the collapse the
		// LedgerReader contract forbids. The error is still returned so each
		// caller's own degradation path keeps working.
		return nil, err
	}
	s.rows = rows
	s.takenAt = s.now.Now().Time()
	s.loaded = true
	return rows, nil
}

// Post delegates — the snapshot is a read cache and never a write path.
func (s *ledgerSnapshot) Post(
	ctx context.Context,
	spawnerSessionID string,
	row LedgerRow,
) error {
	return s.inner.Post(ctx, spawnerSessionID, row)
}

// Patch delegates and applies the write to the snapshot's own copy of the row.
//
// It used to DROP the snapshot, on the rule that what Rows returns is always what
// a read at that instant returned. That rule cost a full ledger decode per patch,
// and the heartbeat poster patches every live session on its own cadence: measured
// on v0.465.0, 425 patches in one 150 s window across 124 sessions, so the 5 s TTL
// never survived and every Rows call in between re-decoded the whole array. That
// miss path was 1285.18 MB of the 1553.75 MB the window attributed to
// `(*ledgerClient).Rows`.
//
// Merging the patch into the cached row keeps the freshness the drop was for — the
// patched row reflects the write immediately — without discarding the rows the
// patch did not touch. A patch carries the authoritative new value for every field
// it names, so the merged row is what a re-read would have returned for those
// fields; the untouched rows stay at the TTL's staleness bound, which is what they
// would have been anyway.
//
// A session the snapshot is not holding is left alone: Patch cannot create a row
// (the store answers ErrLedgerRowAbsent), so nothing a reader can see has changed.
// A patch that cannot be merged drops the snapshot instead — a cache that cannot
// represent a write it acknowledged is worse than no cache.
func (s *ledgerSnapshot) Patch(
	ctx context.Context,
	sessionID string,
	patch LedgerPatch,
) error {
	err := s.inner.Patch(ctx, sessionID, patch)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		return nil
	}
	for index := range s.rows {
		if s.rows[index].SessionID != sessionID {
			continue
		}
		merged, ok := applyLedgerPatch(s.rows[index], patch)
		if !ok {
			s.loaded = false
			return nil
		}
		// Copy before mutating: earlier callers hold the slice this cache last
		// returned, and mutating it in place would be a data race.
		next := make([]LedgerRow, len(s.rows))
		copy(next, s.rows)
		next[index] = merged
		s.rows = next
		return nil
	}
	return nil
}

// applyLedgerPatch returns row with patch's fields applied, and whether the merge
// succeeded.
//
// The merge runs through JSON rather than a hand-written field switch because
// LedgerPatch is already keyed by the WIRE field names — the same names the row's
// tags carry — so the two spellings cannot drift apart.
//
// The merged document is decoded into a FRESH row, not into a copy of the cached
// one. That is what lets a `null` patch value clear a field: `json.Unmarshal`
// treats null as a no-op against a string, so decoding into the old value would
// leave `ended_at` standing while the store had cleared it — the exact "this turn
// has no verdict yet" state NewTurnStartedLedgerPatch writes.
func applyLedgerPatch(row LedgerRow, patch LedgerPatch) (LedgerRow, bool) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return row, false
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &merged); err != nil {
		return row, false
	}
	for key, value := range patch {
		merged[key] = value
	}
	encoded, err = json.Marshal(merged)
	if err != nil {
		return row, false
	}
	var out LedgerRow
	if err := json.Unmarshal(encoded, &out); err != nil {
		return row, false
	}
	return out, true
}
