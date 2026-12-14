// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetcolours reads each session's live agent colour.
package fleetcolours

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// ProjectLabel is the short project label for a cwd.
//
// ⚠️ `/` and `Users` are dropped from the path before the last two segments are joined, so
// `/Users/bborbe/Documents/workspaces/x` reads `workspaces/x` rather than `workspaces/x`
// prefixed by the home dir — and `/Users/bborbe` alone collapses to `bborbe`.
func ProjectLabel(cwd string) string {
	if cwd == "" {
		return "—"
	}
	var parts []string
	for _, part := range strings.Split(cwd, "/") {
		if part == "" || part == "Users" {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "—"
}

// CountsOf counts rows by colour.
func CountsOf(rows []map[string]any) map[string]int {
	counts := map[string]int{}
	for _, row := range rows {
		if colour, ok := row["colour"].(string); ok {
			counts[colour]++
		}
	}
	return counts
}

// LastColour is the last agent-colour record in a transcript — the live colour.
//
// ⚠️ **Scan BACKWARDS and stop at the first line that parses with a colour.** That is
// exactly the line a forward pass would have kept last, and the forward loop cost 3.2 s of a
// fleet-board render over 45 live transcripts.
//
// ⚠️ **Match the quoted type VALUE, not `"type":"agent-color"`** — the latter assumes
// compact separators, so a serialization change upstream would silently report every session
// as `default`.
//
// A nil return means the transcript exists but carries no record: colour never set.
func LastColour(path string) *string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	text := string(raw)
	marker := `"agent-color"`
	end := len(text)
	for {
		at := strings.LastIndex(text[:end], marker)
		if at < 0 {
			return nil
		}
		start := strings.LastIndex(text[:at], "\n") + 1
		stop := strings.Index(text[at:], "\n")
		if stop < 0 {
			stop = len(text)
		} else {
			stop += at
		}
		var record map[string]any
		if json.Unmarshal([]byte(text[start:stop]), &record) == nil {
			if colour, ok := record["agentColor"].(string); ok && colour != "" {
				return &colour
			}
		}
		end = start
	}
}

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
		doc := map[string]any{"sessions": census.Rows, "panes_read": census.PanesRead}
		if session == "" {
			counts := CountsOf(rowsAsMaps(census.Rows))
			doc["counts"] = counts
			doc["backlog"] = backlogTotal(counts)
			// ⚠️ nil, never 0: a failed read cannot count panes.
			if census.PanesRead {
				doc["paned"] = panedTotal(census.Rows)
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

// rowsAsMaps adapts rows for CountsOf.
func rowsAsMaps(rows []Row) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"colour": row.Colour})
	}
	return out
}

// backlogTotal sums the backlog colours.
func backlogTotal(counts map[string]int) int {
	total := 0
	for _, colour := range Backlog {
		total += counts[colour]
	}
	return total
}

// panedTotal counts rows with a known pane.
func panedTotal(rows []Row) int {
	total := 0
	for _, row := range rows {
		if row.Pane != nil {
			total++
		}
	}
	return total
}
