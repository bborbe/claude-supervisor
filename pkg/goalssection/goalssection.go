// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalssection is the one home of the `## Goals` region walk.
//
// Ported from `scripts/owner.py`'s `goals_section()` and `declares()`.
//
// ⚠️ This is the only region a declaration counts in, and the narrowness is the
// point. A whole-file substring match also matches a `# Progress` entry, a quoted
// comment or an unrelated section that merely MENTIONS the goal — and every such
// match made a goal look covered by a topic manager whose keep-alive never touches
// it, which suppresses a real card. A page with no `## Goals` heading declares
// nothing.
//
// The board, the crash card and the ownership verdict all read this walk, so the
// section boundary cannot disagree between them.
package goalssection

import "strings"

// goalsHeading is the heading whose body is the declaration list.
const goalsHeading = "## goals"

// Section returns the lines under the page's `## Goals` heading, up to the next
// level-1/2 heading.
//
// ⚠️ Any level-1 or level-2 heading ends the section, whatever its text — a
// `# Progress` immediately after `## Goals` is a different section.
//
// ⚠️ A `###` subsection stays INSIDE `## Goals`. A topic page groups its goals under
// `### Lever …` sub-headings (measured 2026-11-25 on `23 Topics/Development Pipeline
// Throughput.md`: 54 goals under four `###` levers, and an any-heading rule saw 6
// intro lines and declared none of them).
//
// The lines are returned as they appear, unstripped: a caller that matches on a list
// marker needs the original indentation.
func Section(text string) []string {
	lines := make([]string, 0, 16)
	inside := false
	for _, line := range strings.Split(text, "\n") {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "#") {
			level := len(stripped) - len(strings.TrimLeft(stripped, "#"))
			if level <= 2 {
				inside = strings.ToLower(stripped) == goalsHeading
			}
			continue
		}
		if inside {
			lines = append(lines, line)
		}
	}
	return lines
}

// Declares reports whether the page lists `[[goal]]` as a goals-list entry.
//
// ⚠️ Only a list entry declares. A `## Goals` section routinely carries prose
// recording a goal's REMOVAL, and a section-wide `[[…]]` scan reads that retraction as
// a declaration — measured four times on 2026-09-20. Over-matching here makes a goal
// look covered and suppresses its real card, so only a `-`/`*` bullet whose FIRST
// wikilink is the goal counts.
//
// Obsidian resolves `[[link]]` case-insensitively, so `[[my goal]]` against
// `My Goal.md` DOES declare it; a case-sensitive test would card a covered manager.
func Declares(text, goal string) bool {
	wanted := strings.ToLower(goal)
	for _, line := range Section(text) {
		trimmedLeft := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmedLeft, "- ") && !strings.HasPrefix(trimmedLeft, "* ") {
			continue
		}
		start := strings.Index(line, "[[")
		if start < 0 {
			continue
		}
		ends := make([]int, 0, 3)
		for _, marker := range []string{"]]", "|", "#"} {
			if index := strings.Index(line[start:], marker); index >= 0 {
				ends = append(ends, start+index)
			}
		}
		if len(ends) == 0 {
			continue
		}
		end := ends[0]
		for _, candidate := range ends {
			if candidate < end {
				end = candidate
			}
		}
		target := strings.ToLower(strings.TrimSpace(line[start+2 : end]))
		if target == wanted {
			return true
		}
	}
	return false
}
