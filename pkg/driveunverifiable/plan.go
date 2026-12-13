// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"sort"
	"strconv"
)

// PlanResult is one row the round acted on: its mutated entry and the decision taken.
type PlanResult struct {
	Entry    map[string]any
	Decision Decision
}

// Plan advances every entry's streak and acts on at most `maxActions` rows at the threshold.
//
// It mutates the entries it is given — they ARE the merge payload — and returns the acted rows,
// the rows held back by the cap this round, and the deduped entry slice.
//
// ⚠️ **The cap is applied AFTER every streak is advanced, never before.** A held-back row must
// still have its `unverifiable_streak` written this round, or its count resets and it can never
// reach the threshold again — the backlog would silently empty itself.
//
// ⚠️ **A row whose pane does not resolve is returned as `observation` and never counted against
// `maxActions`.** The cap is spent only on rows that resolve a pane and therefore have something
// to act on; charging a slot to a row nobody can act on is the 102-of-114 case this rule removes.
//
// ⚠️ **Duplicates are merged, not dropped.** `drive-ledger.py merge` REFUSES a payload carrying a
// session twice, so the whole round's ledger write would be lost. The merge keeps step 0's
// `reprobe_verdict`/`reprobe_probe` fields, which the digest candidate does not carry.
//
// Ordering is longest-streak-first with a session-id tie-break, so a backlog drains oldest-first
// and two runs over the same ledger are identical.
func Plan(
	entries []map[string]any,
	ledger map[string]any,
	roundTag string,
	paneFor func(sid string) string,
	paneText func(pane string) *string,
	link func(pane string) string,
	maxActions int,
) (acted, held []PlanResult, deduped []map[string]any) {
	prior := map[string]map[string]any{}
	for _, row := range mapSlice(ledger, "entries") {
		if sid := mapString(row, "session_id"); sid != "" {
			prior[sid] = row
		}
	}

	// Dedupe by session id, merging the fields the retained copy lacks.
	seen := map[string]int{}
	deduped = make([]map[string]any, 0, len(entries))
	for i, entry := range entries {
		key := mapString(entry, "session_id")
		if key == "" {
			key = "anonymous-" + strconv.Itoa(i)
		}
		if at, ok := seen[key]; ok {
			kept := deduped[at]
			for _, field := range []string{"reprobe_verdict", "reprobe_probe", "task_file", "probe"} {
				if mapString(kept, field) == "" && mapString(entry, field) != "" {
					kept[field] = entry[field]
				}
			}
			continue
		}
		seen[key] = len(deduped)
		deduped = append(deduped, entry)
	}

	ledgerRound := mapString(ledger, "round")
	type candidate struct {
		entry map[string]any
		sid   string
	}
	var candidates []candidate
	for _, entry := range deduped {
		sid := mapString(entry, "session_id")
		streak, streakRound := Advance(entry, prior[sid], ledgerRound, roundTag)
		entry["unverifiable_streak"] = streak
		entry["unverifiable_round"] = streakRound
		unverifiable := mapString(entry, "verdict") == "unverifiable"
		entry["unverifiable_action"] = ""
		entry["unverifiable_observation"] = ""
		if unverifiable {
			entry["unverifiable_action"] = mapString(prior[sid], "unverifiable_action")
			entry["unverifiable_observation"] = mapString(prior[sid], "unverifiable_observation")
		}
		// `>=`, not `==`: a row held back by the cap keeps advancing, so an equality test
		// would never match it again. The ACTION marker stops a repeat action; the observation
		// marker is deliberately NOT part of this test, because an observation took no action.
		if streak >= Threshold && mapString(entry, "unverifiable_action") == "" {
			candidates = append(candidates, candidate{entry: entry, sid: sid})
		}
	}

	// Resolve the pane BEFORE the cap slice: `paneFor` is the cheap lookup and the expensive
	// text read stays inside Decide, so a held-back row still costs no read.
	var paneless, resolving []candidate
	for _, c := range candidates {
		if pane := paneFor(c.sid); pane != "" {
			resolving = append(resolving, c)
			_ = pane
		} else if mapString(c.entry, "unverifiable_observation") == "" {
			// The observation marker stops a REPEAT observation, nothing else: a gone session
			// is named once, not every round.
			paneless = append(paneless, c)
		}
	}
	longestFirst := func(list []candidate) {
		sort.SliceStable(list, func(i, j int) bool {
			si, sj := mapInt(list[i].entry, "unverifiable_streak"), mapInt(list[j].entry, "unverifiable_streak")
			if si != sj {
				return si > sj
			}
			return list[i].sid < list[j].sid
		})
	}
	longestFirst(resolving)
	longestFirst(paneless)

	if maxActions < 0 {
		maxActions = 0
	}
	chosen := resolving
	if len(chosen) > maxActions {
		chosen = chosen[:maxActions]
	}
	// ⚠️ Clamp the slice start: Python's `resolving[max(0, max_actions):]` returns empty when
	// the cap exceeds the row count, while an unclamped Go slice panics.
	rest := maxActions
	if rest > len(resolving) {
		rest = len(resolving)
	}
	held = make([]PlanResult, 0, len(resolving)-rest)
	for _, c := range resolving[rest:] {
		held = append(held, PlanResult{Entry: c.entry})
	}

	acted = make([]PlanResult, 0, len(paneless)+len(chosen))
	for _, c := range paneless {
		decision := Decide(c.sid, c.entry, "", nil, link)
		c.entry["unverifiable_observation"] = string(decision.Action)
		acted = append(acted, PlanResult{Entry: c.entry, Decision: decision})
	}
	for _, c := range chosen {
		pane := paneFor(c.sid)
		decision := Decide(c.sid, c.entry, pane, paneText(pane), link)
		c.entry["unverifiable_action"] = string(decision.Action)
		acted = append(acted, PlanResult{Entry: c.entry, Decision: decision})
	}
	return acted, held, deduped
}

// mapSlice reads a list field, rendering a non-list as nil.
func mapSlice(m map[string]any, key string) []map[string]any {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}
