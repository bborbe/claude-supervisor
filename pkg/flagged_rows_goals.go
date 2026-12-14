// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

// FlaggedGoalsOf returns the goal names under a page's `goals:` frontmatter key —
// the port of `goals_of()`, reading through the one normaliser.
//
// It deliberately does NOT reproduce the Python's `\[\[([^\]|#]+)\]\]` match. That
// regex drops a wikilink carrying an alias (`[[X|alias]]`) or a heading
// (`[[X#heading]]`), and it reads only wikilinks, never the bare-item list shape.
// A row whose goal is written either way therefore never matches its goal filter,
// and `resolve_owner` in `scripts/flagged-rows.py` falls through to the `FLEET`
// sentinel — the row is misattributed, not filtered out.
//
// Three shapes newly resolve here: the alias, the heading, and the bare item
// (`- X`). The bare item is the one the Python drops that
// `goalsdeclaration.GoalNames` admits. A caller that needs the old, narrower
// eligibility must not use this function.
//
// Returns an empty slice (not nil) when the key is absent or names none.
func FlaggedGoalsOf(block string) []string {
	if names := goalsdeclaration.GoalNames(block); len(names) > 0 {
		return names
	}
	return []string{}
}
