// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "sync/atomic"

// TaskIndexHolder carries the session-id index from the reader that builds it to
// the spawn path that answers from it.
//
// It is a holder rather than a field on either side because the two ends are
// constructed independently: the flagged rows source reads the rows, and the
// roster server answers the resume guard. A nil holder is legal on both sides —
// the source skips the publish and the server falls back to the scan — which is
// what a daemon wired without an index, and every test that does not care, gets.
//
// The value is replaced whole on each tick rather than mutated, so a reader never
// observes a half-built map: an atomic pointer swap is the publish.
type TaskIndexHolder struct {
	index atomic.Pointer[taskIndexValue]
	// hits and fallbacks count what the lookup path did, so a measurement can
	// tell "the index answered" from "the scan ran" without a profiler. A pprof
	// symbol count cannot: a working index hit allocates almost nothing, so it
	// reads zero samples exactly when the fix works.
	hits      atomic.Int64
	fallbacks atomic.Int64
}

// TaskIndexStats is one reading of the lookup counters.
type TaskIndexStats struct {
	// Hits is the number of lookups the index answered.
	Hits int64
	// Fallbacks is the number of lookups that reached the full scan.
	Fallbacks int64
}

// RecordHit notes that the index answered a lookup.
func (h *TaskIndexHolder) RecordHit() {
	if h == nil {
		return
	}
	h.hits.Add(1)
}

// RecordFallback notes that a lookup reached the scan.
func (h *TaskIndexHolder) RecordFallback() {
	if h == nil {
		return
	}
	h.fallbacks.Add(1)
}

// Stats returns the counters as one reading.
func (h *TaskIndexHolder) Stats() TaskIndexStats {
	if h == nil {
		return TaskIndexStats{}
	}
	return TaskIndexStats{Hits: h.hits.Load(), Fallbacks: h.fallbacks.Load()}
}

// taskIndexValue is the boxed form of an index, so a nil TaskIndex can still be
// stored (a tick that read no task rows publishes an empty index, not nothing).
type taskIndexValue struct {
	index TaskIndex
}

// Set publishes index for every later reader.
func (h *TaskIndexHolder) Set(index TaskIndex) {
	if h == nil {
		return
	}
	h.index.Store(&taskIndexValue{index: index})
}

// Get returns the published index, or nil when nothing has been published yet.
func (h *TaskIndexHolder) Get() TaskIndex {
	if h == nil {
		return nil
	}
	v := h.index.Load()
	if v == nil {
		return nil
	}
	return v.index
}
