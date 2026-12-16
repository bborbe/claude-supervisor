// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// unparsedBlocker is manager-predispatch.py's UNPARSED_BLOCKER sentinel: the key
// declares blockers and not one parsed as a name.
const unparsedBlocker = "<unparsed blocked_by entry>"

// BlockedByResult is the computed blocker verdict: every entry resolved against
// the tasks directory, an unreadable or statusless blocker counting as unmet.
type BlockedByResult struct {
	Entries []string
	Unmet   []string
	Blocked bool
}

// BlockedByVerdict resolves every `blocked_by` entry against tasksDir — the port
// of `manager-predispatch.blocked_by_verdict()`.
func BlockedByVerdict(block, tasksDir string, index map[string]string) BlockedByResult {
	entries := fmWikilinks(block, "blocked_by")
	if len(entries) == 0 && fmListBody(block, "blocked_by") != nil {
		return BlockedByResult{
			Entries: []string{},
			Unmet:   []string{unparsedBlocker},
			Blocked: true,
		}
	}
	unmet := []string{}
	for _, name := range entries {
		if blockerStatus(tasksDir, name, index) != "completed" {
			unmet = append(unmet, name)
		}
	}
	return BlockedByResult{Entries: entries, Unmet: unmet, Blocked: len(unmet) > 0}
}

// blockerStatus returns the named blocker's status, "" when unreadable.
func blockerStatus(tasksDir, name string, index map[string]string) string {
	data, err := os.ReadFile(resolveTaskFile(tasksDir, name, index))
	if err != nil {
		return ""
	}
	frontmatter, ok := splitFrontmatter(string(data))
	if !ok {
		return ""
	}
	return fmScalar(frontmatter, "status")
}

// taskIndex is `{lowercased entry name: entry name}` for tasksDir.
func taskIndex(tasksDir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		out[strings.ToLower(entry.Name())] = entry.Name()
	}
	return out
}

// resolveTaskFile resolves `name`'s task file case-insensitively, falling back to
// the plain join on a miss.
func resolveTaskFile(tasksDir, name string, index map[string]string) string {
	entry, ok := index[strings.ToLower(name+".md")]
	if !ok || entry == "" {
		entry = name + ".md"
	}
	return filepath.Join(tasksDir, entry)
}

// fmListBody returns the text `key:` declares its items in — inline or block —
// else nil. It is the port of `manager-predispatch.fm_list_body()`.
func fmListBody(frontmatter, key string) *string {
	quoted := regexp.QuoteMeta(key)
	inline := regexp.MustCompile(`(?m)^` + quoted + `:(.*)$`).FindStringSubmatch(frontmatter)
	if inline == nil {
		return nil
	}
	rest := inline[1]
	if strings.TrimSpace(rest) != "" && strings.TrimSpace(rest) != "[]" {
		return &rest
	}
	block := regexp.MustCompile(
		`(?m)^` + quoted + `:\s*\n((?:[ \t]+-.*\n?)*)`).FindStringSubmatch(frontmatter)
	if block == nil || block[1] == "" {
		return nil
	}
	return &block[1]
}

// fmWikilinks returns every `[[...]]` under `key:`, YAML-unescaped — the port of
// `manager-predispatch.fm_wikilinks()`.
func fmWikilinks(frontmatter, key string) []string {
	body := fmListBody(frontmatter, key)
	if body == nil {
		return nil
	}
	matches := regexp.MustCompile(`\[\[(.+?)\]\]`).FindAllStringSubmatch(*body, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, strings.ReplaceAll(match[1], "''", "'"))
	}
	return out
}

// fmScalar returns the trimmed scalar value of `key`, "" when absent — the port
// of `manager-predispatch.fm_scalar()`.
func fmScalar(frontmatter, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.*)$`).
		FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// splitFrontmatter returns the leading frontmatter block, and whether one exists
// — the port of `manager-predispatch.split_frontmatter()`.
func splitFrontmatter(text string) (string, bool) {
	match := regexp.MustCompile(`(?s)^---\n(.*?)\n---`).FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1], true
}
