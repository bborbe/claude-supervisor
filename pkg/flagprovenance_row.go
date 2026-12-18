// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"slices"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// GoalNamesFromRow normalises a vault-api row's raw `goals:` entries to goal
// names. The list projection carries each entry as the page wrote it — a
// `[[wikilink]]` keeps its brackets — so the brackets, an alias/heading suffix
// and surrounding quotes are stripped and the YAML apostrophe escape undone, the
// same normalisation the frontmatter reader applied.
func GoalNamesFromRow(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		text := strings.TrimSpace(entry)
		text = strings.Trim(text, `"'`)
		text = strings.TrimPrefix(text, "[[")
		text = strings.TrimSuffix(text, "]]")
		if at := strings.IndexAny(text, "|#"); at >= 0 {
			text = text[:at]
		}
		text = sweepgate.UnescapeApostrophes(strings.TrimSpace(text))
		if text != "" {
			out = append(out, text)
		}
	}
	return out
}

// The row-keyed twins of the flag-provenance and stand-down predicates.
//
// `flag-provenance` and `standdown-order` answered a raw frontmatter block
// because their caller handed them a file path. The vault-api row now carries
// the same fields typed (Flag, FlagSetBy, FlagSetAt, ApprovedAt, Stopped,
// StopDate), so the CLI reads the row and these predicates answer from it —
// vault-api is the one owner of how a page's frontmatter parses.

// FlagSetRow reports whether the row's flag is set.
//
// vault-api has already applied the page's own `flag:` truthiness rule when it
// projected `Flag`, so the per-kind spellings live in the index and are not
// restated here.
func FlagSetRow(row VaultAPIRow) bool {
	return row.Flag
}

// FlagAdmitsRow reports whether the row's flag opens it — the flag is set and
// the provenance names an opening actor.
func FlagAdmitsRow(row VaultAPIRow) bool {
	return row.Flag && slices.Contains(OpeningActors, strings.TrimSpace(row.FlagSetBy))
}

// FlagRefusalRow names why the row's flag does not admit it, or nil when it does.
func FlagRefusalRow(row VaultAPIRow) *string {
	if !FlagSetRow(row) {
		reason := "not flagged"
		return &reason
	}
	if slices.Contains(OpeningActors, strings.TrimSpace(row.FlagSetBy)) {
		return nil
	}
	reason := "agent-set-flag"
	return &reason
}

// IsApprovedRow reports whether the row is approved — by its `approved_at`, or
// by the operator's own flag. An agent-set flag approves nothing.
func IsApprovedRow(row VaultAPIRow) bool {
	if strings.TrimSpace(row.ApprovedAt) != "" {
		return true
	}
	return FlagAdmitsRow(row)
}

// ApprovalInstantRow is the raw timestamp the row's approval took effect at, or
// nil when the row is not approved. A legacy flag predates `flag_set_at` and
// returns "" — the caller picks its fallback rather than this function inventing
// a clock.
func ApprovalInstantRow(row VaultAPIRow) *string {
	if approved := strings.TrimSpace(row.ApprovedAt); approved != "" {
		return &approved
	}
	if !FlagAdmitsRow(row) {
		return nil
	}
	if row.FlagSetAt != nil {
		value := row.FlagSetAt.Format(time.RFC3339)
		return &value
	}
	empty := ""
	return &empty
}

// IsStoppedRow reports whether the stand-down marker still stands for this row.
//
// True (skip the row) when the row is stopped AND any of: the stop has no
// readable instant, the flag does not admit the row, the flag has no readable
// instant, or the stop is strictly newer than the flag. A tie opens the row.
func IsStoppedRow(row VaultAPIRow) bool {
	if !row.Stopped {
		return false
	}
	if row.StopDate == nil {
		return true
	}
	if !FlagAdmitsRow(row) {
		return true
	}
	if row.FlagSetAt == nil {
		return true
	}
	return row.StopDate.After(*row.FlagSetAt)
}
