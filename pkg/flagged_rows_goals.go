// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"regexp"
	"strings"
)

// This file is slice 3 of the `scripts/flagged-rows.py` → Go port: `goals_of()`.
//
// ⚠️ This is a FAITHFUL port, so it keeps `goals_of`'s exact behaviour, which is
// narrower than `pkg/goalsdeclaration.GoalNames`: the `\[\[([^\]|#]+)\]\]` match
// drops a wikilink carrying an alias (`[[X|alias]]`) or a heading (`[[X#h]]`),
// and it reads only the wikilinks, not the bare-item list shape. The task's
// Out-of-Scope says "Changing behaviour; this is a pure port", so replicating the
// drop is correct here; switching to GoalNames is a deliberate behaviour change
// for the manager to decide, not something this port should smuggle in.

// flaggedGoalLink is `goals_of`'s `\[\[([^\]|#]+)\]\]`.
var flaggedGoalLink = regexp.MustCompile(`\[\[([^\]|#]+)\]\]`)

// FlaggedGoalsOf returns the `[[wikilinks]]` under a page's `goals:` frontmatter
// key — the port of `goals_of()`. It scans from the first line beginning
// `goals:` to the next line whose first byte is a word character (or the end),
// then extracts the plain wikilink names. Returns an empty slice when the key is
// absent or names none.
func FlaggedGoalsOf(block string) []string {
	var captured strings.Builder
	found := false
	for _, line := range strings.Split(block, "\n") {
		if !found {
			if strings.HasPrefix(line, "goals:") {
				found = true
				captured.WriteString(strings.TrimPrefix(line, "goals:"))
			}
			continue
		}
		// Stop at the next frontmatter key — a line whose first byte is a word char.
		if len(line) > 0 && isFlaggedWordByte(line[0]) {
			break
		}
		captured.WriteString("\n")
		captured.WriteString(line)
	}
	if !found {
		return []string{}
	}
	out := []string{}
	for _, match := range flaggedGoalLink.FindAllStringSubmatch(captured.String(), -1) {
		out = append(out, strings.TrimSpace(match[1]))
	}
	return out
}

// isFlaggedWordByte reports whether b is a `\w` character (`[A-Za-z0-9_]`), the
// class `goals_of`'s lookahead stops at.
func isFlaggedWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
