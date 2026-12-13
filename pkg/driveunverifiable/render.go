// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"strconv"
	"strings"
)

// Render is the `UNVERIFIABLE` block plus the two paste-ready blocks.
//
// ⚠️ **One line per acted row, however long the list.** A summary line is exactly the shape a
// build that never read a pane would also produce, which is why the rows are rendered here
// rather than left to prose in the command file.
//
// ⚠️ **Held rows are NAMED, not counted away.** A bare "N held back" leaves the operator unable
// to tell which sessions are queued, and a silent cap is indistinguishable from a threshold that
// stopped firing.
func Render(acted, held []PlanResult, maxActions int) string {
	lines := []string{
		"UNVERIFIABLE — a session unverifiable " + strconv.Itoa(Threshold) +
			"+ consecutive rounds, what its pane read returned, and the outcome " +
			"(observation = no pane resolved, not actioned)",
	}
	for _, row := range acted {
		entry, decision := row.Entry, row.Decision
		lines = append(lines, "  "+nameOf(entry)+" ["+shortSID(entry)+"] · streak "+
			strconv.Itoa(streakOf(entry))+" · pane "+orDash(decision.Pane)+" · "+string(decision.Action))
		lines = append(lines, "      pane: "+decision.PaneLine)
		switch {
		case decision.Action == ActionObservation:
			lines = append(lines, "      not actioned: no card, no cap slot")
		case decision.Closer != "":
			lines = append(lines, "      closer: "+decision.Closer)
		default:
			lines = append(lines, "      why: "+decision.Why)
		}
	}
	if len(acted) == 0 {
		lines = append(lines, "  (none)")
	}

	lines = append(lines, "UNVERIFIABLE NUDGES — paste each line into NUDGES")
	nudges := 0
	for _, row := range acted {
		if row.Decision.Action != ActionNudge {
			continue
		}
		nudges++
		lines = append(lines, "  TO: "+nameOf(row.Entry)+" | "+row.Decision.Text)
	}
	if nudges == 0 {
		lines = append(lines, "  (none)")
	}

	lines = append(lines,
		"UNVERIFIABLE ESCALATIONS — paste into ESCALATION and post one attention card each")
	var escalations []PlanResult
	for _, row := range acted {
		if row.Decision.Action == ActionEscalation {
			escalations = append(escalations, row)
		}
	}
	if len(escalations) > 0 {
		lines = append(lines, "  unverifiable for "+strconv.Itoa(Threshold)+" or more consecutive rounds")
		for _, row := range escalations {
			decision := row.Decision
			lines = append(lines, "    "+nameOf(row.Entry)+" ["+shortSID(row.Entry)+"] · pane "+
				orDash(decision.Pane)+" · "+orNoJump(decision.Link)+" — "+decision.PaneLine+
				" → "+decision.Why)
			lines = append(lines, "      card: "+decision.Text)
		}
	} else {
		lines = append(lines, "  (none)")
	}

	if len(held) > 0 {
		lines = append(lines, "UNVERIFIABLE HELD BACK — at the threshold, deferred to a later "+
			"round by the per-round cap of "+strconv.Itoa(maxActions)+"; their streaks keep advancing")
		for _, row := range held {
			lines = append(lines, "  "+nameOf(row.Entry)+" ["+shortSID(row.Entry)+"] · streak "+
				strconv.Itoa(streakOf(row.Entry)))
		}
	}
	return strings.Join(lines, "\n")
}

// DigestRender is the marked form of `block` as it is written into the round's digest.
func DigestRender(block string) string {
	return DigestBegin + "\n" + strings.TrimRight(block, "\n") + "\n" + DigestEnd
}

// nameOf is the row's display name, or `?`.
func nameOf(entry map[string]any) string {
	if name := mapString(entry, "name"); name != "" {
		return name
	}
	return "?"
}

// shortSID is the first eight characters of the row's session id.
func shortSID(entry map[string]any) string {
	sid := mapString(entry, "session_id")
	if len(sid) > 8 {
		return sid[:8]
	}
	return sid
}

// streakOf is the row's streak, defaulting to the threshold.
func streakOf(entry map[string]any) int {
	if streak := mapInt(entry, "unverifiable_streak"); streak != 0 {
		return streak
	}
	return Threshold
}

// orDash renders an empty pane as an em dash.
func orDash(pane string) string {
	if pane == "" {
		return "—"
	}
	return pane
}

// orNoJump names the missing jump target rather than rendering an empty field.
func orNoJump(link string) string {
	if link == "" {
		return "no pane — no jump target rendered"
	}
	return link
}
