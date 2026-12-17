// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"fmt"
	"sort"
	"strings"
)

// handoverOrder returns the operator-bound rows: prod first, closest to SC.
func handoverOrder(rows []Row) []Row {
	out := make([]Row, 0)
	for _, row := range rows {
		if operatorBound[row.Gate] {
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Prod != out[j].Prod {
			return out[i].Prod
		}
		if out[i].OpenBoxes != out[j].OpenBoxes {
			return out[i].OpenBoxes < out[j].OpenBoxes
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// spokenLine is the one line the operator is told aloud.
func spokenLine(count int) string {
	return fmt.Sprintf("%d items need you", count)
}

// paneOrQ renders a pane id or "?" when empty.
func paneOrQ(pane string) string {
	if pane == "" {
		return "?"
	}
	return pane
}

// renderSweep renders the four sections in order as one string.
func renderSweep(sweep Sweep) string {
	out := make([]string, 0)
	out = append(out, fmt.Sprintf("Sweep (%d live, %d parked)", sweep.LiveCount, len(sweep.Parked)))
	if tally := stateTally(sweep); tally != "" {
		out = append(out, "  "+tally)
	}
	if sweep.SourceNote != "" {
		out = append(out, "  "+sweep.SourceNote)
	}
	out = append(out, renderParkedRows(sweep.Parked)...)
	out = append(out, renderNotParkedRows(sweep.NotParked)...)
	out = append(out, renderHandover(sweep.Parked)...)
	out = append(out, renderRootCause(sweep.Causes)...)
	out = append(out, renderManagers(sweep.Managers)...)
	return strings.Join(out, "\n") + "\n"
}

// stateTally renders the four-state tally line, or "" when all zero.
func stateTally(sweep Sweep) string {
	tally := make(map[string]int, len(states))
	for _, row := range append(append([]Row{}, sweep.Parked...), sweep.NotParked...) {
		tally[row.State]++
	}
	parts := make([]string, 0)
	for _, state := range states {
		if tally[state] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", state, tally[state]))
		}
	}
	return strings.Join(parts, " · ")
}

// renderParkedRows renders the parked sweep rows sorted by name.
func renderParkedRows(rows []Row) []string {
	sorted := append([]Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	out := make([]string, 0)
	for _, row := range sorted {
		head := fmt.Sprintf("  %-13s [%4s] %-50s  %s",
			row.State, paneOrQ(row.Pane), truncRunes(row.Name, 50), row.CauseLabel)
		if row.Gate != "" {
			head += " · gate " + row.Gate
		} else if row.Cause == CAUSE_CLOCK || row.State == STATE_EXTERNAL {
			head += " · machine-bound"
		} else {
			head += " · not gated"
		}
		if len(row.Flags) > 0 {
			head += fmt.Sprintf(" [%s]", strings.Join(row.Flags, " "))
		}
		if row.StateReason != "" {
			head += " · " + row.StateReason
		}
		out = append(out, head)
		out = append(out, renderRowDetail(row)...)
	}
	return out
}

// renderRowDetail renders the indented detail lines for a parked row.
func renderRowDetail(row Row) []string {
	out := make([]string, 0)
	if row.Watcher != "" {
		out = append(out, "         watcher: "+row.Watcher)
	}
	if row.ETA != "" {
		out = append(out, "         ETA: "+row.ETA)
	}
	if row.Wait != "" {
		out = append(out, "         waiting on: "+row.Wait)
	}
	if row.Jump != "" {
		out = append(out, "         "+row.Jump)
	}
	return out
}

// renderNotParkedRows renders the not-parked block.
func renderNotParkedRows(rows []Row) []string {
	if len(rows) == 0 {
		return nil
	}
	out := []string{fmt.Sprintf("  not parked (%d)", len(rows))}
	sorted := append([]Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, row := range sorted {
		line := fmt.Sprintf("  %-13s [%4s] %-50s",
			row.State, paneOrQ(row.Pane), truncRunes(row.Name, 50))
		if row.StateReason != "" {
			line += "  " + row.StateReason
		}
		out = append(out, line)
		if row.Jump != "" {
			out = append(out, "         "+row.Jump)
		}
	}
	return out
}

// renderHandover renders the Handover section.
func renderHandover(parked []Row) []string {
	rows := handoverOrder(parked)
	out := []string{"", "Handover", spokenLine(len(rows))}
	for _, row := range rows {
		line := fmt.Sprintf("  [%4s] %-50s  gate %s",
			paneOrQ(row.Pane), truncRunes(row.Name, 50), row.Gate)
		if row.Prod {
			line += " · prod"
		}
		line += " · " + row.CauseLabel
		out = append(out, line)
		if row.Wait != "" {
			out = append(out, "         waiting on: "+row.Wait)
		}
		if row.Answer != "" {
			out = append(out, "         recommended: "+row.Answer)
		}
		if row.Jump != "" {
			out = append(out, "         "+row.Jump)
		}
	}
	return out
}

// renderRootCause renders the Root cause section.
func renderRootCause(state CausesState) []string {
	out := []string{"", "Root cause"}
	recurring := unownedCauses(state, recurrenceThreshold)
	listed := make([]string, 0)
	for _, cause := range recurring {
		mechanism, ok := causeMechanism[cause]
		if !ok {
			continue
		}
		listed = append(listed, fmt.Sprintf("  %s — %s days · mechanism: %s",
			cause, countDisplay(state, cause), mechanism))
	}
	if len(listed) == 0 {
		out = append(out, "  none — no cause class has recurred on two or more days")
		return out
	}
	return append(out, listed...)
}

// renderManagers renders the Managers to query section.
func renderManagers(managers []Row) []string {
	out := []string{"", fmt.Sprintf("Managers to query (%d)", len(managers))}
	sorted := append([]Row(nil), managers...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, row := range sorted {
		out = append(out, fmt.Sprintf("  %s  [%s]", row.Name, paneOrQ(row.Pane)))
		if row.NextItem != "" {
			out = append(out, "         next: "+truncRunes(row.NextItem, 120))
		}
		if row.Wait != "" {
			out = append(out, "         blocked by: "+row.Wait)
		}
		if row.Jump != "" {
			out = append(out, "         "+row.Jump)
		}
	}
	if len(managers) > 0 {
		out = append(out, "Question: "+MANAGER_QUESTION)
	}
	return out
}
