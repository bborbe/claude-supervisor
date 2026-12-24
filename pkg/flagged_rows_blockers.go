// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"path/filepath"
	"regexp"
	"strings"
)

// This file is slice 2 of the `scripts/flagged-rows.py` → Go port: the
// `blocked_by` reading and the blocker-resolution drop. It ports
// `_listed_blockers()`, `_blocker_completed()` and `blocked_by_of()`.

var (
	// flaggedBlockedByKey is `^blocked_by:[ \t]*(.*)$` (MULTILINE).
	flaggedBlockedByKey = regexp.MustCompile(`(?m)^blocked_by:[ \t]*(.*)$`)
	// flaggedStatusKey is `^status:[ \t]*(.*)$` (MULTILINE).
	flaggedStatusKey = regexp.MustCompile(`(?m)^status:[ \t]*(.*)$`)
)

// FlaggedListedBlockers returns every name under `blocked_by`, resolved or not —
// the port of `_listed_blockers()`. Both frontmatter shapes are read: an inline
// scalar (`blocked_by: "[[X]]"`, `[]`, `[ ]`) and an indented `- item` list.
func FlaggedListedBlockers(block string) []string {
	loc := flaggedBlockedByKey.FindStringSubmatchIndex(block)
	if loc == nil {
		return nil
	}
	inline := strings.TrimSpace(block[loc[2]:loc[3]])
	if inline != "" {
		if inline == "[]" || inline == "[ ]" {
			return nil
		}
		// Strip quotes on the inline form too, so `blocked_by: '[[X]]'` yields the
		// same name the list form does.
		return []string{strings.Trim(inline, `'"`)}
	}
	out := []string{}
	for _, line := range strings.Split(block[loc[1]:], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			item := strings.TrimSpace(line)
			if strings.HasPrefix(item, "-") {
				out = append(out, strings.Trim(strings.TrimSpace(item[1:]), `'"`))
			}
			continue
		}
		break
	}
	return out
}

// FlaggedBlockerCompleted reports whether the blocker's task file in tasksDir
// reads `status: completed` — the port of `_blocker_completed()`. False on any
// doubt: a missing or unreadable file, or no `status:` key, means "cannot verify
// it is done", which the caller keeps as still-blocked.
//
// The live top folder is searched first, then tasksDir/archive/, so a blocker
// task archived after it finished still reads as completed.
func FlaggedBlockerCompleted(name, tasksDir string) bool {
	title := strings.Trim(strings.TrimSpace(name), `'"`)
	if strings.HasPrefix(title, "[[") && strings.HasSuffix(title, "]]") {
		title = title[2 : len(title)-2]
	}
	title = strings.ToLower(strings.TrimSpace(strings.SplitN(title, "|", 2)[0]))
	for _, entry := range TaskPageEntries(tasksDir) {
		if strings.ToLower(strings.TrimSuffix(entry.Base, ".md")) != title {
			continue
		}
		text := FlaggedReadText(filepath.Join(tasksDir, filepath.FromSlash(entry.RelPath)))
		frontmatter := ""
		if text != "" {
			frontmatter = FlaggedFrontmatter(text)
		}
		match := flaggedStatusKey.FindStringSubmatch(frontmatter)
		if match == nil {
			return false
		}
		return strings.Trim(strings.TrimSpace(match[1]), `'"`) == "completed"
	}
	return false
}

// FlaggedBlockedByOf returns the row's unresolved blockers — the port of
// `blocked_by_of()`. A blocker whose task file in tasksDir reads
// `status: completed` is RESOLVED and dropped; a blocker that cannot be verified
// stays. An empty tasksDir means "do not resolve" (the Python `tasks_dir=None`
// case), so every listed blocker is returned.
func FlaggedBlockedByOf(block, tasksDir string) []string {
	names := FlaggedListedBlockers(block)
	if tasksDir == "" {
		return names
	}
	out := []string{}
	for _, name := range names {
		if !FlaggedBlockerCompleted(name, tasksDir) {
			out = append(out, name)
		}
	}
	return out
}
