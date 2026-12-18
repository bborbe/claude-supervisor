// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue

import (
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// unparsedBlocker is manager-predispatch's UNPARSED_BLOCKER sentinel: the key
// declares blockers and not one parsed as a name.
const unparsedBlocker = "<unparsed blocked_by entry>"

// wikilinkEntry captures one `[[...]]` target in a raw blocked_by entry.
var wikilinkEntry = regexp.MustCompile(`\[\[(.+?)\]\]`)

// BlockedByResult is the computed blocker verdict: every entry resolved against
// the task status index, an unreadable or statusless blocker counting as unmet.
type BlockedByResult struct {
	Entries []string
	Unmet   []string
	Blocked bool
}

// BlockedByVerdict resolves the row's `blocked_by` entries against the task
// status index — the port of `manager-predispatch.blocked_by_verdict()`, over
// the typed vault-api row.
//
// statuses maps a blocker's lowered task name (with or without `.md`) to its
// status; a blocker absent from the map is unreadable and counts as unmet.
func BlockedByVerdict(row pkg.VaultAPIRow, statuses map[string]string) BlockedByResult {
	entries := blockedByWikilinks(row.BlockedBy)
	if len(entries) == 0 && row.BlockedByScalar {
		// A legacy scalar `blocked_by: '[[X]]'` projects as an empty list; its
		// wikilink targets live on BlockedByRaw, so a scalar row is parsed the way
		// the frontmatter reader parsed it instead of always reading unparsed.
		entries = blockedByWikilinks([]string{row.BlockedByRaw})
	}
	if len(entries) == 0 && (len(row.BlockedBy) > 0 || row.BlockedByScalar) {
		return BlockedByResult{
			Entries: []string{},
			Unmet:   []string{unparsedBlocker},
			Blocked: true,
		}
	}
	unmet := []string{}
	for _, name := range entries {
		key := strings.ToLower(name)
		status := statuses[key]
		if status == "" {
			status = statuses[key+".md"]
		}
		if status != "completed" {
			unmet = append(unmet, name)
		}
	}
	return BlockedByResult{Entries: entries, Unmet: unmet, Blocked: len(unmet) > 0}
}

// blockedByWikilinks returns every `[[...]]` target in the row's raw blocked_by
// entries, YAML-unescaped — the port of `manager-predispatch.fm_wikilinks()`. An
// entry carrying no wikilink is not an entry.
func blockedByWikilinks(entries []string) []string {
	var out []string
	for _, entry := range entries {
		matches := wikilinkEntry.FindAllStringSubmatch(entry, -1)
		for _, match := range matches {
			out = append(out, strings.ReplaceAll(match[1], "''", "'"))
		}
	}
	return out
}
