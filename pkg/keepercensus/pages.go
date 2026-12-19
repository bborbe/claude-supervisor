// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package keepercensus is the Go home of `scripts/keeper-census.py` — the fleet
// round's keeper census (every live session has exactly one keeper).
//
// This file is slice 1: the page reads (`_read`, `frontmatter`, `scalar`, `links`,
// `section_links`, `page_dirs`, `session_ids`, `scan`). The parity rows in
// testdata/pages_golden.jsonl were captured from the Python by
// testdata/capture_pages.py before the port existed.
package keepercensus

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

// Page directory names, newest naming first — the satellite vaults still carry
// the pre-2026-09-13 layer names.
var (
	// TopicDirs are the topic page directories.
	TopicDirs = []string{"23 Topics", "22 Topics"}
	// GoalDirs are the goal page directories.
	GoalDirs = []string{"24 Goals", "23 Goals"}
	// TaskDirs are the task page directories.
	TaskDirs = []string{"25 Tasks", "24 Tasks"}
)

// TerminalStatuses are the page statuses a census skips.
var TerminalStatuses = map[string]bool{"completed": true, "aborted": true}

// nullValues are YAML's spellings of "nothing" — read as a literal, `null` joins
// every such page into one row.
var nullValues = map[string]bool{"": true, "~": true, "null": true, "none": true, "nil": true}

// Read returns a file's text, or "" when it cannot be read — the port of
// `keeper-census.py`'s `_read()`.
func Read(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

var frontmatterRE = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---`)

// Frontmatter returns the page's frontmatter block, or "" — a page with none
// carries no session id either. The port of `keeper-census.py`'s `frontmatter()`.
func Frontmatter(text string) string {
	match := frontmatterRE.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// Scalar returns the first value of a scalar frontmatter key, or "" when the key
// is absent or holds a YAML null spelling — the port of `keeper-census.py`'s
// `scalar()`.
//
// ⚠️ `[ \t]*`, never `\s*`: `\s` eats the newline, so an empty key would capture
// the NEXT key as its value.
func Scalar(fm, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	if nullValues[strings.ToLower(value)] {
		return ""
	}
	return value
}

var linkTargetRE = regexp.MustCompile(`\[\[([^\]|#]+)`)

// Links returns the wikilink targets of a list key — the port of
// `keeper-census.py`'s `links()`. `goals:` goes through `goalsdeclaration.GoalNames`
// instead.
func Links(fm, key string) []string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*(?:\n[ \t-].*)*)`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return []string{}
	}
	matches := linkTargetRE.FindAllStringSubmatch(match[1], -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// SectionLinks returns the wikilinks of a `## <heading>` bullet list — the topic
// page's declared goals. The port of `keeper-census.py`'s `section_links()`.
//
// The section ends at the next H1 or H2, or at EOF: a topic page carries `# Split`
// sections after `## Goals`, and a `## Goals` that ends the file still declares.
func SectionLinks(text, heading string) []string {
	headingRE := regexp.MustCompile(`(?m)^## ` + regexp.QuoteMeta(heading) + `$`)
	loc := headingRE.FindStringIndex(text)
	if loc == nil {
		return []string{}
	}
	rest := text[loc[1]:]
	end := len(rest)
	if term := regexp.MustCompile(`(?m)^#{1,2} `).FindStringIndex(rest); term != nil {
		end = term[0]
	}
	itemRE := regexp.MustCompile(`(?m)^[ \t]*[-*][ \t]+\[\[([^\]|#]+)`)
	matches := itemRE.FindAllStringSubmatch(rest[:end], -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// PageDirs returns the page directories that exist under `vault` — the census's
// own layout probe. The port of `keeper-census.py`'s `page_dirs()`.
func PageDirs(vault string) []string {
	names := make([]string, 0, len(TopicDirs)+len(GoalDirs)+len(TaskDirs))
	names = append(names, TopicDirs...)
	names = append(names, GoalDirs...)
	names = append(names, TaskDirs...)
	out := make([]string, 0, len(names))
	for _, name := range names {
		path := filepath.Join(vault, name)
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			out = append(out, path)
		}
	}
	return out
}

// SessionIDs returns every session id the page records — `claude_session_id` plus
// `metrics_sessions[].session_id` — sorted. The port of `keeper-census.py`'s
// `session_ids()`.
//
// ⚠️ This is the JOIN (which live session is this page?), never an ownership read:
// ownership is `VerdictOf`, and the manager a goal or topic page records is
// `PageSessionID`. Do not let a second ownership decision grow here.
func SessionIDs(fm string) []string {
	ids := map[string]struct{}{}
	if primary := Scalar(fm, "claude_session_id"); primary != "" {
		ids[primary] = struct{}{}
	}
	inBlock := false
	for line := range strings.SplitSeq(fm, "\n") {
		line = strings.TrimRight(line, "\r")
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			before, _, _ := strings.Cut(line, ":")
			inBlock = strings.TrimSpace(before) == "metrics_sessions"
			continue
		}
		if !inBlock {
			continue
		}
		trimmed := strings.TrimLeft(strings.TrimSpace(line), "- ")
		key, value, found := strings.Cut(trimmed, ":")
		if !found || strings.TrimSpace(key) != "session_id" {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `'"`)
		if value != "" && !nullValues[strings.ToLower(value)] {
			ids[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// PageKey identifies a page by kind and name.
type PageKey struct {
	Kind string
	Name string
}

// Page is one non-terminal vault page as the census reads it.
type Page struct {
	Kind   string
	Name   string
	FM     string
	Sids   []string
	Status string
	Phase  string
	Goals  []string
	Topics []string
}

// ScanResult is what `Scan` returns.
type ScanResult struct {
	Pages     []*Page
	BySession map[string][]*Page
	// BySessionOrder is the order sessions were first seen while scanning —
	// Python's `by_session` dict insertion order.
	BySessionOrder []string
	ByName         map[PageKey]*Page
	GoalTopics     map[string][]string
}

// Scan reads every non-terminal page of `vault`, its session ids and the
// topic→goal edges — the port of `keeper-census.py`'s `scan()`.
//
// `ByName` indexes every non-terminal page ("no such page" must not read like "a
// page with no session id"); `BySession` indexes only pages that record one.
func Scan(vault string) ScanResult {
	result := ScanResult{
		BySession:  map[string][]*Page{},
		ByName:     map[PageKey]*Page{},
		GoalTopics: map[string][]string{},
	}
	kinds := []struct {
		kind string
		dirs []string
	}{
		{"topic", TopicDirs},
		{"goal", GoalDirs},
		{"task", TaskDirs},
	}
	for _, kd := range kinds {
		for _, dirname := range kd.dirs {
			directory := filepath.Join(vault, dirname)
			info, err := os.Stat(directory)
			if err != nil || !info.IsDir() {
				continue
			}
			entries, readErr := os.ReadDir(directory)
			if readErr != nil {
				continue
			}
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			sort.Strings(names)
			for _, filename := range names {
				if !strings.HasSuffix(filename, ".md") {
					continue
				}
				text := Read(filepath.Join(directory, filename))
				fm := Frontmatter(text)
				if TerminalStatuses[Scalar(fm, "status")] {
					continue
				}
				ids := SessionIDs(fm)
				page := &Page{
					Kind:   kd.kind,
					Name:   strings.TrimSuffix(filename, ".md"),
					FM:     fm,
					Sids:   ids,
					Status: Scalar(fm, "status"),
					Phase:  Scalar(fm, "phase"),
					Goals:  []string{},
					Topics: []string{},
				}
				if kd.kind == "task" {
					if goals := goalsdeclaration.GoalNames(fm); goals != nil {
						page.Goals = goals
					}
				}
				if kd.kind == "goal" {
					page.Topics = Links(fm, "topics")
				}
				result.Pages = append(result.Pages, page)
				key := PageKey{Kind: kd.kind, Name: page.Name}
				if _, ok := result.ByName[key]; !ok {
					result.ByName[key] = page
				}
				for _, sid := range ids {
					if _, seen := result.BySession[sid]; !seen {
						result.BySessionOrder = append(result.BySessionOrder, sid)
					}
					result.BySession[sid] = append(result.BySession[sid], page)
				}
				if kd.kind == "topic" {
					for _, goal := range SectionLinks(text, "Goals") {
						result.GoalTopics[goal] = append(result.GoalTopics[goal], page.Name)
					}
				}
			}
		}
	}
	// A goal's `topics:` frontmatter is the declaring side that survives its topic
	// page being archived, so it is unioned with the topic's own `## Goals` list
	// rather than replacing it.
	for _, page := range result.Pages {
		if page.Kind != "goal" {
			continue
		}
		for _, topic := range page.Topics {
			if !slices.Contains(result.GoalTopics[page.Name], topic) {
				result.GoalTopics[page.Name] = append(result.GoalTopics[page.Name], topic)
			}
		}
	}
	return result
}
