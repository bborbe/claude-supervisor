// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership

import "strings"

// splitLines mirrors Python's str.splitlines for the line endings a vault page carries:
// an empty string yields no lines, and a trailing newline does not produce a phantom last line.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// GoalsSection returns the lines under the page's "## Goals" heading, up to the next level-1 or
// level-2 heading.
//
// This is the only region a declaration counts in, and the narrowness is the point: a whole-file
// match also matches a "# Progress" entry, a quoted comment or an unrelated section that merely
// mentions the goal, and every such match made a goal look covered by a manager whose keep-alive
// never touches it — which suppresses a real card. A page with no "## Goals" heading declares
// nothing. A "###" subsection stays INSIDE the section: a topic page groups its goals under
// "### Lever …" headings, and an any-heading rule would end the section at the first of them.
func GoalsSection(text string) []string {
	lines := []string{}
	inside := false
	for _, line := range splitLines(text) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "#") {
			level := len(stripped) - len(strings.TrimLeft(stripped, "#"))
			if level <= 2 {
				inside = strings.ToLower(stripped) == "## goals"
			}
			continue
		}
		if inside {
			lines = append(lines, line)
		}
	}
	return lines
}

// Declares reports whether the page lists [[goal]] as a list entry under "## Goals".
//
// Only a list entry declares. A "## Goals" section routinely carries prose recording a goal's
// REMOVAL, and a section-wide link scan reads that retraction as a declaration. Over-matching
// makes a goal look covered and suppresses its real card, so only a "-"/"*" bullet whose FIRST
// wikilink is the goal counts. The comparison is case-insensitive because Obsidian resolves
// links case-insensitively — a case-sensitive test would card a covered manager.
func Declares(text string, goal string) bool {
	wanted := strings.ToLower(goal)
	for _, line := range GoalsSection(text) {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		start := strings.Index(line, "[[")
		if start == -1 {
			continue
		}
		end := -1
		for _, sep := range []string{"]]", "|", "#"} {
			if idx := strings.Index(line[start:], sep); idx != -1 {
				if abs := start + idx; end == -1 || abs < end {
					end = abs
				}
			}
		}
		if end == -1 {
			continue
		}
		if strings.ToLower(strings.TrimSpace(line[start+2:end])) == wanted {
			return true
		}
	}
	return false
}
