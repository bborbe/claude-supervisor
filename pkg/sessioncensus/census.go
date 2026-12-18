// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import "time"

// Fleet is the coverage family, as the Go flagged-rows classifier reported it.
type Fleet struct {
	// Counts is kind -> role -> state -> n. Every kind/role pair present is
	// rendered with ALL five states, a missing state as 0: a zero-absent tick
	// must still emit absent=0 or the coverage denominator breaks on the days
	// coverage is best.
	Counts map[string]map[string]map[string]int
	// Ages is role -> the observed time-to-open of its absent rows, in
	// seconds. A role with no absent row has no entry and emits no age.
	Ages map[string][]float64
}

// Census is one run's whole result.
type Census struct {
	// Sessions is one entry per live registry session, in no required order.
	Sessions []Session
	// Now is the injected clock's instant; it becomes last_success.
	Now time.Time
	// Fleet is nil when the classifier was unavailable.
	Fleet *Fleet
	// FleetUntimed counts absent rows with no transcript, so a quantile's
	// population is visibly smaller than the absent count.
	FleetUntimed int
	// FleetErr is the classifier's failure; non-empty exactly when Fleet is nil.
	FleetErr string
	// Kills is the startup-kill count since local midnight, or nil when the
	// wrapper log could not be read. nil omits the series; it is never 0.
	Kills *int
	// Partial marks a run in which a bounded reader did not finish.
	Partial bool
	// PartialReason names the reader that did not finish; empty on a clean run.
	PartialReason string
}
