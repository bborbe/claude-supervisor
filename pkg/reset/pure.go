// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package reset is the Go port of `scripts/reset.py`.
package reset

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// goalsHeading is the section heading the member list lives under.
const goalsHeading = "## Goals"

// listItemPattern matches one member link inside the section.
var listItemPattern = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)

// Slug is the file-name form of a topic name: lowercase, every run of non-alphanumerics
// collapsed to one hyphen, leading and trailing hyphens removed.
//
// ⚠️ **Only `[a-z0-9]` survive**, so a non-ASCII letter is a separator rather than a letter —
// `Ünïcode Topic` becomes `n-code-topic`, not `unicode-topic`. That is the Python's behaviour
// and it is captured, not corrected.
func Slug(topic string) string {
	lower := strings.ToLower(topic)
	var b strings.Builder
	pendingHyphen := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if pendingHyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			pendingHyphen = false
			b.WriteRune(r)
			continue
		}
		pendingHyphen = true
	}
	return b.String()
}

// MembersOf is the member names a topic page's `## Goals` section declares, in order.
//
// A page with no `## Goals` section declares nothing, which is `nil` — never an error.
func MembersOf(topicPage string) ([]string, error) {
	raw, err := os.ReadFile(topicPage)
	if err != nil {
		return nil, err
	}
	return MembersOfText(string(raw)), nil
}

// MembersOfText is `MembersOf` over already-read text.
//
// ⚠️ **The section end is `## ` or `# `, never `### `**, and it is found by scanning rather than
// by a regex lookahead because Go's RE2 has none. The heading's trailing whitespace is consumed
// greedily first — which is why a `## Goals` followed by a blank line and a `## Next` section
// reads that next section's list items as members, exactly as the Python does.
func MembersOfText(text string) []string {
	at := strings.Index(text, goalsHeading)
	if at < 0 {
		return nil
	}
	// The heading must start a line.
	if at > 0 && text[at-1] != '\n' {
		return nil
	}
	rest := text[at+len(goalsHeading):]
	trimmed := strings.TrimLeft(rest, " \t\r\n\f\v")
	if trimmed == rest || !strings.HasSuffix(rest[:len(rest)-len(trimmed)], "\n") {
		return nil
	}
	body := trimmed
	if cut := sectionEnd(body); cut >= 0 {
		body = body[:cut]
	}
	members := make([]string, 0, 8)
	for _, line := range strings.Split(body, "\n") {
		item := listItemPattern.FindStringSubmatch(line)
		if item == nil {
			continue
		}
		members = append(members, strings.TrimSpace(item[1]))
	}
	return members
}

// sectionEnd is the index of the next `\n## ` or `\n# `, or -1.
func sectionEnd(body string) int {
	h2 := strings.Index(body, "\n## ")
	h1 := strings.Index(body, "\n# ")
	switch {
	case h2 < 0:
		return h1
	case h1 < 0:
		return h2
	case h2 < h1:
		return h2
	default:
		return h1
	}
}

// TaskRow is one task page's tracked-set inputs as vault-api serves them: the
// page's name and the raw `goals:` entries the list projection carries.
type TaskRow struct {
	// Name is the task page name — the file's base name without its `.md` suffix.
	Name string
	// Goals is the page's `goals:` list as vault-api serves it: each entry keeps
	// its `[[wikilink]]` brackets when the page wrote one, or is a bare name.
	Goals []string
}

// goalLinkPattern pulls the name out of a `[[Name]]` wikilink entry.
var goalLinkPattern = regexp.MustCompile(`\[\[(.+?)\]\]`)

// goalEmptySpellings are every spelling of "declares nothing" for one entry.
var goalEmptySpellings = map[string]bool{"": true, "[]": true, "null": true, "~": true}

// GoalNames normalises a task row's raw `goals:` entries to goal names.
//
// vault-api serves the list projection's `goals` entries as the page wrote them —
// a `[[wikilink]]` keeps its brackets — so the tracked set strips them here and
// undoes YAML's `”` apostrophe escape, the same normalisation the frontmatter
// reader applied before the row projection replaced it.
func GoalNames(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		matches := goalLinkPattern.FindAllStringSubmatch(entry, -1)
		if len(matches) == 0 {
			name := strings.Trim(strings.TrimSpace(entry), `"'`)
			if goalEmptySpellings[strings.ToLower(name)] {
				continue
			}
			names = append(names, strings.ReplaceAll(name, "''", "'"))
			continue
		}
		for _, match := range matches {
			name := strings.ReplaceAll(strings.TrimSpace(match[1]), "''", "'")
			if goalEmptySpellings[strings.ToLower(name)] {
				continue
			}
			names = append(names, name)
		}
	}
	return names
}

// TrackedDeps are the reads the tracked-set computation needs.
type TrackedDeps struct {
	// MembersOf reads a topic page's declared members.
	MembersOf func(page string) ([]string, error)
	// TaskRows returns the vault's task rows from the vault-api projection. An
	// error is a failed read, never "no tasks" — the caller must not report an
	// empty tracked set on an outage.
	TaskRows func() ([]TaskRow, error)
}

// TrackedSet is the tasks a subject tracks, and the report lines.
//
// ⚠️ **A task joins the set two ways** — it is named directly, or its `goals:` frontmatter
// names one of the members. Missing the second arm would silently shrink the tracked set for
// every task that declares its goal rather than being listed on it.
//
// ⚠️ **Goals come from the vault-api row projection, never from the page text.** A
// `goals:` line quoted inside a `# Progress` entry is body text, not a declaration,
// and the index's typed `goals` field carries only the frontmatter declaration.
func TrackedSet(
	subject, branch, page string, cfg VaultConfig, deps TrackedDeps,
) ([]string, error) {
	members := []string{subject}
	if branch == "topic" {
		read, err := deps.MembersOf(page)
		if err != nil {
			return nil, err
		}
		members = read
	}
	memberSet := map[string]bool{}
	for _, name := range members {
		memberSet[name] = true
	}
	tasksDir := filepath.Join(expandHome(cfg.Path), cfg.TasksDir)
	rows, err := deps.TaskRows()
	if err != nil {
		return nil, err
	}
	var direct, viaGoals []string
	for _, row := range rows {
		name := row.Name
		if memberSet[name] {
			direct = append(direct, name)
			continue
		}
		for _, goal := range GoalNames(row.Goals) {
			if memberSet[goal] {
				viaGoals = append(viaGoals, name)
				break
			}
		}
	}
	source := "goal " + subject
	if branch == "topic" {
		source = page + " ## Goals (" + itoa(len(members)) + " members)"
	}
	lines := []string{
		"  source   " + source,
		"  source   goals: frontmatter of " + tasksDir + " (" + itoa(len(viaGoals)) + " tasks)",
		"  tracked  " + itoa(len(direct)+len(viaGoals)) + " tasks (" + itoa(len(direct)) + " declared directly)",
	}
	all := append(append([]string{}, direct...), viaGoals...)
	sort.Strings(all)
	for _, name := range all {
		lines = append(lines, "    - "+name)
	}
	return lines, nil
}

// itoa is strconv.Itoa without the import churn.
func itoa(value int) string {
	return strconv.Itoa(value)
}
