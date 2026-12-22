// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"sync"
	"time"
)

// DefaultSharedIndexSnapshotMaxAge bounds how old the shared index snapshot may
// be before a consumer falls back to a direct read. It covers the flagged
// tick's default 15-minute refresh interval plus the serve grace, so a running
// tick keeps the snapshot fresh and a disabled or failing tick ages it out.
const DefaultSharedIndexSnapshotMaxAge = 16 * time.Minute

// SharedIndexSnapshot holds the last full index read (the projected topic,
// goal and task rows) together with the flagged rows derived from it.
//
// The flagged tick already reads the whole projected index on every refresh;
// the session census reads the same three lists every 60 s tick to resolve live
// sessions to their anchor pages and to build its fleet coverage family.
// Sharing the tick's read removes the census's own download: the census serves
// from the last published snapshot while it is no older than the caller's
// bound, and falls back to a direct read when no fresh snapshot exists (the
// tick is disabled, the first start, or a failing refresh).
//
// The published slices are shared and never copied: callers MUST treat them as
// read-only and must not sort or modify them in place — the same contract
// VaultReadCache documents for its cached rows.
//
// A nil *SharedIndexSnapshot is a valid no-op: Publish does nothing and Load
// reports no snapshot, so a wiring that passes nil keeps the direct reads.
type SharedIndexSnapshot struct {
	mu    sync.RWMutex
	index map[string][]VaultAPIRow
	rows  []FlaggedRow
	at    time.Time
	set   bool
}

// NewSharedIndexSnapshot returns an empty shared index snapshot.
func NewSharedIndexSnapshot() *SharedIndexSnapshot {
	return &SharedIndexSnapshot{}
}

// Publish records one full index read and the flagged rows derived from it.
func (s *SharedIndexSnapshot) Publish(
	index map[string][]VaultAPIRow,
	rows []FlaggedRow,
	at time.Time,
) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index, s.rows, s.at, s.set = index, rows, at, true
}

// Load returns the published index rows, the flagged rows and the read time
// when the snapshot is no older than maxAge. A zero or negative maxAge accepts
// any published snapshot. The slices are shared: treat them as read-only.
func (s *SharedIndexSnapshot) Load(
	maxAge time.Duration,
	now time.Time,
) (map[string][]VaultAPIRow, []FlaggedRow, time.Time, bool) {
	if s == nil {
		return nil, nil, time.Time{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.set {
		return nil, nil, time.Time{}, false
	}
	if maxAge > 0 && now.Sub(s.at) > maxAge {
		return nil, nil, s.at, false
	}
	return s.index, s.rows, s.at, true
}
