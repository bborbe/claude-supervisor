// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sort"
	"strings"
)

// GateRecord is one attention record, reduced to the fields the attribution reads.
type GateRecord struct {
	SessionID string
	// Pane is the pane id the record was raised from, or "" for a pane-less
	// (headless) asker.
	Pane string
	// Kind is the record's class — only `permission` and `question` are gates.
	Kind string
}

// GateAttribution maps a gated session to a sentence naming its pane and gate kind.
//
// Only a gate kind attributes a gate: an `idle` record of a gated session is not
// one, and must not lend its kind or its pane to the attribution. The `pane <id>`
// form is the one who-needs-me's `_PANE_REF` parses, so the string a reader joins
// on is the string the feed already speaks.
func GateAttribution(needs []GateRecord, gateIDs map[string]bool) map[string]string {
	panes := map[string]map[string]bool{}
	kinds := map[string]map[string]bool{}
	for _, r := range needs {
		if !gateIDs[r.SessionID] || r.Pane == "" {
			continue
		}
		if r.Kind != "permission" && r.Kind != "question" {
			continue
		}
		if panes[r.SessionID] == nil {
			panes[r.SessionID] = map[string]bool{}
			kinds[r.SessionID] = map[string]bool{}
		}
		panes[r.SessionID][r.Pane] = true
		kinds[r.SessionID][r.Kind] = true
	}

	out := make(map[string]string, len(panes))
	for sid, ps := range panes {
		ids := sortedPaneIDs(ps)
		ks := sortedKeys(kinds[sid])
		if len(ids) == 1 && len(ks) == 1 {
			out[sid] = "pane " + ids[0] + " — open " + ks[0] + " gate"
			continue
		}
		noun := "pane"
		if len(ids) > 1 {
			noun = "panes"
		}
		out[sid] = noun + " " + strings.Join(ids, ", ") + " — open " + strings.Join(ks, ", ") + " gates"
	}
	return out
}

// sortedPaneIDs orders pane ids shortest-first then lexically, so `3` precedes `12`
// and a multi-pane sentence reads stably.
func sortedPaneIDs(ps map[string]bool) []string {
	ids := make([]string, 0, len(ps))
	for p := range ps {
		ids = append(ids, p)
	}
	sort.Slice(ids, func(i, j int) bool {
		if len(ids[i]) != len(ids[j]) {
			return len(ids[i]) < len(ids[j])
		}
		return ids[i] < ids[j]
	})
	return ids
}
