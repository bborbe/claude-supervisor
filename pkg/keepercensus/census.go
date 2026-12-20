// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// This file is slice 4 of the `keeper-census.py` → Go port: the census and the
// round's text block (`census`, `_kind_of`, `render`). The parity rows in
// testdata/census_golden.jsonl were captured from the Python by
// testdata/capture_census.py before the port existed.

// Row is one line the census reports for a live session (or a page whose
// session is not live).
type Row struct {
	State   string
	Tier    string
	Name    string
	SID     string
	Keepers []string
	Red     string
	Why     string
}

// tierByKind is the page kind → the tier it makes the session.
var tierByKind = map[string]string{
	"topic": "topic-mgr",
	"goal":  "goal-mgr",
	"task":  "worker",
	"fleet": "fleet-mgr",
}

// operatorKeptNames are the sessions the operator opens and nothing else keeps:
// the Fleet Manager, the Fleet Pusher and the Fleet Triage pass. None holds a
// vault page.
var operatorKeptNames = map[string]bool{
	"Fleet Manager": true,
	"fleet pusher":  true,
	"Fleet Pusher":  true,
	"Fleet Triage":  true,
}

const (
	staleListLimit = 10 // stale-page lines printed before the remainder is counted
	cardRowLimit   = 8  // red rows listed on the card before the remainder is counted
	notLiveLimit   = 10 // dead-session pages printed before the remainder is counted
)

// KindOf maps a tier word back to its page kind — the port of
// `keeper-census.py`'s `_kind_of(tier)`.
func KindOf(tier string) string {
	switch tier {
	case "fleet-mgr":
		return "fleet"
	case "topic-mgr":
		return "topic"
	case "goal-mgr":
		return "goal"
	case "worker":
		return "task"
	}
	return "none"
}

// Census returns every row the census prints, red ones first, plus the mismatch
// lines — the port of `keeper-census.py`'s `census(world)`.
func Census(ctx context.Context, w *World) ([]Row, []string) {
	rows := []Row{}
	mismatches := []string{}
	var stale []string

	liveIDs := make([]string, 0, len(w.Live))
	for sid := range w.Live {
		liveIDs = append(liveIDs, sid)
	}
	sort.Strings(liveIDs)
	for _, sid := range liveIDs {
		record := w.Live[sid]
		page := PageFor(sid, w.BySession)
		name, _ := record["name"].(string)
		if name == "" {
			name = firstRunes(sid, 8)
		}
		if sid == w.Fleet || operatorKeptNames[name] {
			rows = append(rows, Row{
				State: "live", Tier: "fleet-mgr", Name: name, SID: sid,
				Keepers: []string{"operator"}, Why: "kept by the operator by design",
			})
			continue
		}
		if page == nil {
			// `unrecorded`, not `unkept`: a live session no page records is outside
			// the tree. Counting those made the clean line unreachable.
			rows = append(rows, Row{
				State: "unrecorded", Tier: "none", Name: name, SID: sid,
				Keepers: []string{}, Why: "no topic, goal or task page records this session",
			})
			mismatches = append(mismatches, fmt.Sprintf(
				"live session %s (%s) — no page records it", sid, name))
			continue
		}
		keepers, why, cannot := KeepersOf(ctx, page, w)
		state := "live"
		if cannot {
			state = "cannot-tell"
		}
		red := ""
		if !cannot {
			red = Red(keepers)
		}
		rows = append(rows, Row{
			State: state, Tier: tierByKind[page.Kind], Name: page.Name, SID: sid,
			Keepers: keepers, Red: red, Why: why,
		})
	}

	sessionIDs := sessionIDsInOrder(w)
	for _, sid := range sessionIDs {
		pages := w.BySession[sid]
		if _, live := w.Live[sid]; live {
			continue
		}
		page := PageFor(sid, w.BySession)
		// No keeper read: the session is gone, and a probe per dead page is pure cost.
		rows = append(rows, Row{
			State: "not-live", Tier: tierByKind[page.Kind], Name: page.Name, SID: sid,
			Keepers: []string{}, Why: "session is not live",
		})
		stale = append(stale, fmt.Sprintf(
			"page \"%s\" records session %s — the registry does not hold it", page.Name, sid))
		if len(pages) > 1 {
			others := make([]string, 0, len(pages)-1)
			for _, other := range pages[1:] {
				others = append(others, fmt.Sprintf("%s \"%s\"", other.Kind, other.Name))
			}
			mismatches = append(mismatches, fmt.Sprintf(
				"page \"%s\" shares session %s with %s", page.Name, sid, strings.Join(others, ", ")))
		}
	}

	for _, sid := range sessionIDs {
		pages := w.BySession[sid]
		if _, live := w.Live[sid]; !live {
			continue
		}
		kinds := map[string]struct{}{}
		for _, page := range pages {
			kinds[page.Kind] = struct{}{}
		}
		if len(kinds) > 1 {
			named := make([]string, 0, len(pages))
			for _, page := range pages {
				named = append(named, fmt.Sprintf("%s \"%s\"", page.Kind, page.Name))
			}
			mismatches = append(mismatches, fmt.Sprintf(
				"session %s is recorded by pages of %d kinds: %s", sid, len(kinds), strings.Join(named, ", ")))
		}
	}

	// A page recording a session the registry no longer holds is the population
	// the worker keep-alive resumes, and a real vault carries a hundred of them —
	// printing one line each would bury the red rows.
	if len(stale) <= staleListLimit {
		mismatches = append(mismatches, stale...)
	} else if len(stale) > 0 {
		mismatches = append(mismatches, fmt.Sprintf(
			"%d page(s) record a session the registry does not hold — %s; … and %d more",
			len(stale), strings.Join(stale[:3], "; "), len(stale)-3))
	}

	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.Red == "") != (b.Red == "") {
			return a.Red != ""
		}
		ka := precedence[KindOf(a.Tier)]
		kb := precedence[KindOf(b.Tier)]
		if ka != kb {
			return ka < kb
		}
		return a.Name < b.Name
	})
	return rows, mismatches
}

// Render returns the round's text block, the unkept count and the double-kept
// count — the port of `keeper-census.py`'s `render()`. Its LAST line is the
// count line, byte-stable — the `card:` line and every row sit above it.
//
// `card` is the posted card's item id ("" when none); `goalCannot` is the count
// from GoalRungCannot.
func Render(
	rows []Row,
	mismatches []string,
	liveCount int,
	legState map[string]bool,
	vault string,
	card string,
	goalCannot int,
) (string, int, int) {
	unkept := 0
	double := 0
	cannot := 0
	unrecorded := 0
	for _, row := range rows {
		switch row.Red {
		case "unkept":
			unkept++
		case "double-kept":
			double++
		}
		if row.State == "cannot-tell" {
			cannot++
		}
		if row.State == "unrecorded" {
			unrecorded++
		}
	}
	legs := make([]string, 0, len(LegNames))
	for _, name := range LegNames {
		word := "NO"
		if legState[name] {
			word = "yes"
		}
		legs = append(legs, fmt.Sprintf("%s=%s", name, word))
	}
	out := []string{
		fmt.Sprintf("keeper-census: %s", vault),
		"  legs: " + strings.Join(legs, " ") +
			fmt.Sprintf(" · live=%d rows=%d · unrecorded=%d", liveCount, len(rows), unrecorded) +
			fmt.Sprintf(" · cannot-tell=%d · goal-rung-cannot=%d", cannot, goalCannot),
	}
	deadPrinted := 0
	deadHidden := 0
	for _, row := range rows {
		if row.Red != "" {
			why := row.Why
			if why == "" {
				why = strings.Join(row.Keepers, ", ")
			}
			out = append(out, fmt.Sprintf("  RED %-11s %-10s %-56s — %s",
				row.Red, row.Tier, firstRunes(row.Name, 56), why))
			continue
		}
		if row.State == "not-live" {
			// A real vault carries hundreds of these; printing all would bury the fleet.
			deadPrinted++
			if deadPrinted > notLiveLimit {
				deadHidden++
				continue
			}
		}
		detail := ""
		if row.State == "cannot-tell" {
			detail = " · " + row.Why
		}
		keepers := strings.Join(row.Keepers, ", ")
		if keepers == "" {
			keepers = "—"
		}
		out = append(out, fmt.Sprintf("      %-12s %-10s %-56s keeper: %s%s",
			row.State, row.Tier, firstRunes(row.Name, 56), keepers, detail))
	}
	if deadHidden > 0 {
		out = append(out, fmt.Sprintf(
			"      … and %d more page(s) whose session is not live "+
				"(the worker keep-alive's population — never counted red)", deadHidden))
	}
	for _, line := range mismatches {
		out = append(out, "MISMATCH "+line)
	}
	if card != "" {
		out = append(out, "  card: "+card)
	}
	out = append(out, fmt.Sprintf("keeper-census: unkept=%d double-kept=%d sessions=%d",
		unkept, double, liveCount))
	return strings.Join(out, "\n"), unkept, double
}

// sessionIDsInOrder returns the session ids in scan order when the world carries
// it, else sorted.
func sessionIDsInOrder(w *World) []string {
	if len(w.BySessionOrder) > 0 {
		return w.BySessionOrder
	}
	ids := make([]string, 0, len(w.BySession))
	for sid := range w.BySession {
		ids = append(ids, sid)
	}
	sort.Strings(ids)
	return ids
}

// firstRunes returns at most the first n runes of s.
func firstRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
