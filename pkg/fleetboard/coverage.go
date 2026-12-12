// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sort"
	"strings"
)

// Saturation is the fleet working ratio: how much of the live fleet is actually
// working.
type Saturation struct {
	// Numerator counts the RAW REGISTRY STATUS in RunningStatuses, never the
	// `running` bucket. A `busy` session holding an open gate buckets as
	// `needs-input`, so a bucket-based numerator would drop precisely the
	// sessions that are working.
	Numerator int `json:"numerator"`
	// Denominator is the registry size.
	Denominator int `json:"denominator"`
	// Ratio is nil for an empty fleet. "No live sessions" and "no session
	// working" are different answers and must not render alike.
	Ratio *float64 `json:"ratio"`
}

// FleetSaturation computes the ratio from the raw registry statuses.
func FleetSaturation(statuses []string) Saturation {
	numerator := 0
	for _, status := range statuses {
		if RunningStatuses[status] {
			numerator++
		}
	}
	denominator := len(statuses)
	var ratio *float64
	if denominator > 0 {
		r := float64(numerator) / float64(denominator)
		ratio = &r
	}
	return Saturation{Numerator: numerator, Denominator: denominator, Ratio: ratio}
}

// CoverageErrors is the assertion that every source entry reached the rows.
//
// The `extra` check is written over BOTH sources: a row set built from the
// registry alone would fire on every heartbeat row, and relaxing it to "neither
// source" keeps it a real control — a row invented by neither is still caught.
func CoverageErrors(rowIDs []string, registryIDs, freshIDs, heartbeatIDs map[string]bool) []string {
	var errors []string
	if len(rowIDs) != len(unique(rowIDs)) {
		errors = append(errors, "duplicate rows for one session id")
	}
	rows := setOf(rowIDs)
	if missing := difference(registryIDs, rows); len(missing) > 0 {
		errors = append(errors, "registry entries with no row: "+sortedList(missing))
	}
	if beatMissing := difference(heartbeatIDs, rows); len(beatMissing) > 0 {
		errors = append(errors, "heartbeat sessions with no row: "+sortedList(beatMissing))
	}
	if extra := difference(difference(rows, registryIDs), heartbeatIDs); len(extra) > 0 {
		errors = append(errors, "rows from neither the registry nor the heartbeat store: "+sortedList(extra))
	}
	if dropped := difference(intersect(freshIDs, registryIDs), rows); len(dropped) > 0 {
		errors = append(errors, "transcript-fresh sessions missing from the rows: "+sortedList(dropped))
	}
	return errors
}

// TreeErrors is the assertion on the DRAWN tree: every session row appears
// exactly once. CoverageErrors proves the rows exist; this proves they reach the
// paper — a row that is built and never drawn is the same silent drop one step
// later, and it is the failure a tree layout can introduce and a flat list cannot.
func TreeErrors(orderedIDs, rowIDs []string) []string {
	var errors []string
	if len(orderedIDs) != len(unique(orderedIDs)) {
		errors = append(errors, "a session appears more than once in the tree")
	}
	ordered := setOf(orderedIDs)
	rows := setOf(rowIDs)
	if missing := difference(rows, ordered); len(missing) > 0 {
		errors = append(errors, "session rows missing from the tree: "+sortedList(missing))
	}
	if extra := difference(ordered, rows); len(extra) > 0 {
		errors = append(errors, "tree rows with no session row behind them: "+sortedList(extra))
	}
	return errors
}

func setOf(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func unique(ids []string) map[string]bool {
	return setOf(ids)
}

func difference(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if !b[k] {
			out[k] = true
		}
	}
	return out
}

func intersect(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if b[k] {
			out[k] = true
		}
	}
	return out
}

// sortedList renders a set the way the Python board does — `['a', 'b']` — so the
// stderr coverage lines stay byte-comparable in the parity fixture.
func sortedList(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = "'" + k + "'"
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
