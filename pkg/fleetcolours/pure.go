// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetcolours reads each session's live agent colour.
package fleetcolours

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Render is the colour table and its counts.
//
// ⚠️ **When the pane query failed, the pane half is WITHHELD rather than caveated.** The
// original comment states it exactly: *"In place of the count, never beside it: `27 headless`
// with a caveat next to it still reads as a measurement, and the count line is where the
// false claim lived."* The session count stays because this run did measure it — only the
// pane half is withheld. **A session that cannot be checked is UNKNOWN: not in a pane, and
// not headless either.**
func Render(rows []Row, panesRead bool) string {
	var out strings.Builder
	out.WriteString(fmt.Sprintf("%-9s %-10s %-20s %s\n", "COLOUR", "SESSION", "PROJECT", "NAME"))
	sorted := append([]Row{}, rows...)
	sort.SliceStable(sorted, func(a, b int) bool {
		if sorted[a].Colour != sorted[b].Colour {
			return sorted[a].Colour < sorted[b].Colour
		}
		if sorted[a].Project != sorted[b].Project {
			return sorted[a].Project < sorted[b].Project
		}
		return sorted[a].SessionID < sorted[b].SessionID
	})
	for _, row := range sorted {
		name := row.Name
		if name == "" {
			name = "—"
		}
		transcript := row.Transcript
		if transcript == "" {
			transcript = "(no transcript — colour unreadable)"
		}
		out.WriteString(fmt.Sprintf("%-9s %-10s %-20s %s\n",
			row.Colour, shortID(row.SessionID), row.Project, name))
		out.WriteString(fmt.Sprintf("%-9s %-10s %-20s └ %s\n", "", "", "", transcript))
	}

	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Colour]++
	}
	backlog, detail := 0, []string{}
	for _, colour := range Backlog {
		backlog += counts[colour]
		detail = append(detail, fmt.Sprintf("%s %d", colour, counts[colour]))
	}
	paned := 0
	for _, row := range rows {
		if row.Pane != nil {
			paned++
		}
	}
	out.WriteString("\n")
	out.WriteString(fmt.Sprintf("backlog (green/blue/cyan):  %d   (%s)\n", backlog, strings.Join(detail, " · ")))
	out.WriteString(fmt.Sprintf("default (colour never set): %d\n", counts[Default]))
	out.WriteString(fmt.Sprintf("purple (finished):          %d\n", counts["purple"]))
	var others []string
	otherTotal := 0
	for colour, count := range counts {
		if isBacklog(colour) || colour == Default || colour == "purple" || colour == Unknown {
			continue
		}
		others = append(others, fmt.Sprintf("%s %d", colour, count))
		otherTotal += count
	}
	if len(others) > 0 {
		sort.Strings(others)
		out.WriteString(fmt.Sprintf("other:                      %d   (%s)\n",
			otherTotal, strings.Join(others, " · ")))
	}
	out.WriteString(fmt.Sprintf("unknown (no transcript):    %d\n", counts[Unknown]))
	if panesRead {
		out.WriteString(fmt.Sprintf("\n%d live sessions · %d in a wezterm pane · %d headless\n",
			len(rows), paned, len(rows)-paned))
	} else {
		out.WriteString(fmt.Sprintf("\n%d live sessions · ⚠️  `wezterm cli list` unreadable — pane "+
			"membership withheld. A session that cannot be checked is UNKNOWN: not in a pane, "+
			"and not headless either.\n", len(rows)))
	}
	return out.String()
}

// isBacklog reports whether a colour counts as backlog.
func isBacklog(colour string) bool {
	for _, candidate := range Backlog {
		if candidate == colour {
			return true
		}
	}
	return false
}

// shortID is the first eight characters of a session id.
func shortID(sid string) string {
	if len(sid) > 8 {
		return sid[:8]
	}
	return sid
}

// Main runs the colour census.
//
// ⚠️ **`--all` and `--vault NAME` are RETIRED scoping flags: accepted and ignored.** The
// census is always every live session, so there is nothing left for them to select — but
// they are tolerated rather than rejected so callers that still pass them keep working.
//
// ⚠️ **In JSON form, `paned` is `null` when the pane read failed, never `0`.** A failed read
// cannot count panes, and `0` is exactly what a broken transport used to report as a
// measured fact.
func Main(argv []string, deps MainDeps) int {
	var session string
	asJSON := false
	pidTTYs := false
	for index := 0; index < len(argv); index++ {
		switch argv[index] {
		case "--all":
			// retired, tolerated
		case "--vault":
			index++
		case "--session":
			if index+1 < len(argv) {
				index++
				session = argv[index]
			}
		case "--json":
			asJSON = true
		case "--pid-ttys":
			// ⚠️ Exposes what `who-needs-me.py` needs: the pid → tty map, which is
			// internal to `Read` and otherwise unreachable from a subprocess.
			pidTTYs = true
		default:
			fmt.Fprintf(deps.Stderr, "unknown argument: %s\n", argv[index])
			return 2
		}
	}
	if pidTTYs {
		ttys, ok := deps.TTys()
		if !ok {
			// ⚠️ Exit 1, not an empty object: a failed `ps` is not an empty machine.
			fmt.Fprintln(deps.Stderr, "ps unreadable — pid→tty withheld")
			return 1
		}
		encoded, _ := json.MarshalIndent(ttys, "", "  ")
		fmt.Fprintln(deps.Stdout, string(encoded))
		return 0
	}
	if !deps.SessionsExist() {
		fmt.Fprintln(deps.Stderr, "no ~/.claude/sessions")
		return 2
	}

	census := deps.Read(session)
	if session != "" && len(census.Rows) == 0 {
		fmt.Fprintf(deps.Stderr, "no live session matching %q\n", session)
		return 1
	}
	if asJSON {
		// ⚠️ `sessions` is a LIST even when empty, never null. The Python emitted `[]`;
		// a nil slice marshals to `null`, and `scripts/fleet-board.py` iterates the
		// value without a None guard, so an empty census would raise a TypeError the
		// board's except tuple does not catch — every render would crash.
		rows := census.Rows
		if rows == nil {
			rows = []Row{}
		}
		doc := map[string]any{"sessions": rows, "panes_read": census.PanesRead}
		if session == "" {
			counts := Counts(census.Rows)
			doc["counts"] = counts
			doc["backlog"] = BacklogCount(counts)
			// ⚠️ nil, never 0: a failed read cannot count panes.
			if census.PanesRead {
				doc["paned"] = PanedCount(census.Rows)
			} else {
				doc["paned"] = nil
			}
			doc["total"] = len(census.Rows)
		}
		encoded, _ := json.MarshalIndent(doc, "", "  ")
		fmt.Fprintln(deps.Stdout, string(encoded))
		return 0
	}
	if session != "" {
		for _, row := range census.Rows {
			fmt.Fprintln(deps.Stdout, row.Colour)
		}
		return 0
	}
	fmt.Fprint(deps.Stdout, Render(census.Rows, census.PanesRead))
	return 0
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout        io.Writer
	Stderr        io.Writer
	SessionsExist func() bool
	Read          func(prefix string) Census
	// TTys is pid → tty, and false when the query failed.
	TTys func() (map[int]string, bool)
}
