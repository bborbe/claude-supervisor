// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalsdeclaration is the ONE normaliser for every shape a vault page's
// `goals:` frontmatter key is written in.
//
// Three consumers in this repo read the same declaration — `manager-predispatch`
// (the tracked set), `reset` (the re-discovered tracked set) and `topic-spawn`
// (the startable-task count per goal). They used to carry their own extractors
// and they disagreed, so a `goals:` block item written as a bare list entry
// vanished from the tracked set with no row and no warning. This package is the
// single home for the read, ported from `scripts/goals-declaration.py`.
//
// The shapes, all live on disk:
//
//	goals:                          block list of wikilinks
//	    - '[[X]]'
//	goals:                          block list of bare items   <- the dropped one
//	    - X
//	goals:                          nested list-of-list
//	    - - X
//	goals: X                        inline scalar
//	goals: ['[[X]]', 'Y']           inline flow list
//
// An empty declaration is not a shape: `goals:`, `goals: []`, `goals: null` and
// `goals: ~` name no goal and are correctly empty — case-insensitively, because
// YAML's null is.
package goalsdeclaration

import (
	"regexp"
	"strings"
)

// goalsKey is the key line. `(.*)$` under multiline so an inline value is
// captured whole.
var goalsKey = regexp.MustCompile(`(?m)^goals:(.*)$`)

// blockItem is a block item: optional indent, then a `-`. `[ \t]*` rather than
// `[ \t]+` because YAML allows a list item flush left, and the walk below is
// anchored to the line after `goals:` so a column-0 `- ` there is a list item
// and nothing else.
var blockItem = regexp.MustCompile(`^[ \t]*-`)

// wikilink is a wikilink's inner text. Used only for a value that is itself one
// or more links.
var wikilink = regexp.MustCompile(`\[\[(.+?)\]\]`)

// emptySpellings is every spelling of "declares nothing", compared
// case-insensitively.
var emptySpellings = map[string]bool{"": true, "[]": true, "null": true, "~": true}

// quotes are the characters YAML uses to quote a scalar.
const quotes = "'\""

// GoalNames returns every goal name the frontmatter's `goals:` key declares, in
// file order, deduplicated.
//
// `frontmatter` is the YAML block's text — with the `---` delimiters removed, or
// without them, since the key is matched by line either way. An absent key and
// every empty spelling return nil.
//
// YAML's `”` escape is undone on the returned names, so a declaration written
// `- '[[Bob”s goal]]'` resolves to `Bob's goal` and matches the page it names.
func GoalNames(frontmatter string) []string {
	if frontmatter == "" {
		return nil
	}
	loc := goalsKey.FindStringSubmatchIndex(frontmatter)
	if loc == nil {
		return nil
	}
	inline := frontmatter[loc[2]:loc[3]]
	rest := strings.TrimSpace(stripComment(inline))
	var names []string
	if rest != "" && !emptySpellings[strings.ToLower(rest)] {
		names = inlineNames(rest)
	} else {
		block := blockItems(frontmatter[loc[1]:])
		names = make([]string, 0, len(block))
		for _, line := range block {
			names = append(names, strip(line))
		}
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.ReplaceAll(name, "''", "'")
		// An item can itself spell emptiness — `goals:` then `    - '[]'` is a live
		// marker in the vault, and returning `[]` as a NAME produces a phantom that
		// matches no page. The empty test applies per item, not only to the whole
		// value.
		if name == "" || emptySpellings[strings.ToLower(name)] || contains(out, name) {
			continue
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		// nil, not an empty slice: "declares nothing" reads the same whether the key
		// is absent, empty, or carries only phantom items, and a consumer checking
		// `== nil` must not depend on which of those it was.
		return nil
	}
	return out
}

// GoalNamesFromEntries normalises a task row's raw `goals:` entries — the list
// vault-api's typed projection carries — to goal names, through the same strip
// rule and de-duplication GoalNames applies to frontmatter text.
//
// Each entry is one value already decoded from YAML, so a wikilink keeps its
// brackets and may carry an alias or heading (`[[Page|alias]]`, `[[Page#Heading]]`)
// that names `Page`; the alias/heading split and the quote/list-marker stripping
// stay in strip so the row reader and the frontmatter reader cannot disagree.
func GoalNamesFromEntries(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := strings.ReplaceAll(strip(entry), "''", "'")
		if name == "" || emptySpellings[strings.ToLower(name)] || contains(out, name) {
			continue
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// strip reduces one declaration item to the bare page name, repeating until
// stable.
//
// Covers `- '[[X]]'`, `goals: X`, `- - X`, `['[[X]]']` and a bare `- X`. The loop
// is what makes the nested shape work: each round removes one layer of `- `, then
// one layer of quotes, then one wikilink wrapper, so a two-deep item needs two
// rounds.
//
// Two narrowings, both the silent-drop class in reverse: a leading `-` is
// stripped only when it is a list marker (followed by whitespace or at
// end-of-string), so a name that legitimately begins with a hyphen survives; and
// the alias/heading split applies only inside a wikilink — `[[Page#Heading]]`
// names `Page`, while a bare name carrying `#` or `|` is a name.
func strip(value string) string {
	value = stripComment(value)
	previous := "\x00" // a sentinel that can never equal the first `value`
	for previous != value {
		previous = value
		value = strings.TrimSpace(value)
		for strings.HasPrefix(value, "-") && (len(value) == 1 || isSpaceTab(value[1])) {
			value = strings.TrimSpace(value[1:])
		}
		for len(value) >= 2 && value[0] == value[len(value)-1] && strings.ContainsRune(quotes, rune(value[0])) {
			value = strings.TrimSpace(value[1 : len(value)-1])
		}
		if strings.HasPrefix(value, "[[") && strings.HasSuffix(value, "]]") {
			value = strings.TrimSpace(headBefore(strings.SplitN(value[2:len(value)-2], "|", 2)[0], "#"))
		}
	}
	return value
}

// opensQuote reports whether a quote character at this position opens a quoted
// value rather than being literal.
//
// Only an item-initial quote opens. Toggling on every `'` reads the apostrophe in
// `The Manager Loop's Coverage Step` as an opening quote, swallows the comma after
// it, and merges two names into one that matches no page.
//
// "Item-initial" has to survive the structure wrapped around the item, so list
// markers and a flow list's opening bracket are stripped before the blankness
// test.
func opensQuote(prefix string) bool {
	trimmed := strings.TrimSpace(prefix)
	trimmed = strings.TrimLeft(trimmed, "-")
	trimmed = strings.TrimSpace(trimmed)
	trimmed = strings.Trim(trimmed, "[")
	return strings.TrimSpace(trimmed) == ""
}

// stripComment drops a YAML inline comment: a `#` preceded by whitespace and
// outside a quoted item and outside a flow list's brackets.
//
// Not cosmetic — a comment-bearing declaration used to work. YAML requires
// whitespace before `#` for it to begin a comment, which is what keeps a `#`
// inside a name intact. Bracket depth is tracked because a flow list is a single
// value: a `#` inside the list's second item would otherwise truncate the whole
// value mid-list.
func stripComment(value string) string {
	var quote byte
	depth := 0
	for index := 0; index < len(value); index++ {
		char := value[index]
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		if strings.IndexByte(quotes, char) >= 0 && opensQuote(value[:index]) {
			quote = char
			continue
		}
		switch char {
		case '[':
			depth++
			continue
		case ']':
			if depth > 0 {
				depth--
			}
			continue
		}
		if char == '#' && depth == 0 && (index == 0 || isSpaceTab(value[index-1])) {
			return strings.TrimRight(value[:index], " \t\r\n\v\f")
		}
	}
	return value
}

// splitOutsideQuotes splits on commas that are not inside a quoted item.
//
// A quoted item's own comma is not a separator: `['[[Name, With Comma]]']` is ONE
// name. YAML's doubled `”` is an escaped apostrophe, not a close-then-open, so
// the pair is consumed as one unit and unescaped later.
func splitOutsideQuotes(text string) []string {
	parts := make([]string, 0, 4)
	var buffer strings.Builder
	var quote byte
	for index := 0; index < len(text); index++ {
		char := text[index]
		if quote != 0 {
			if quote == '\'' && char == '\'' && index+1 < len(text) && text[index+1] == '\'' {
				buffer.WriteString("''")
				index++
				continue
			}
			buffer.WriteByte(char)
			if char == quote {
				quote = 0
			}
			continue
		}
		if strings.IndexByte(quotes, char) >= 0 && opensQuote(buffer.String()) {
			quote = char
			buffer.WriteByte(char)
			continue
		}
		if char == ',' {
			parts = append(parts, buffer.String())
			buffer.Reset()
			continue
		}
		buffer.WriteByte(char)
	}
	parts = append(parts, buffer.String())
	return parts
}

// inlineNames returns the names an inline `goals:` value declares.
//
// The leading `[` decides whether to split: a flow list separates its items with
// commas; a bare scalar does not, and a scalar may legitimately carry a comma of
// its own. A value that IS a wikilink is checked before the single-bracket case,
// because `goals: [[X]]` is YAML's inline nested list holding one link and read
// as a flow list would yield `[X]`, which matches no page.
func inlineNames(rest string) []string {
	if strings.HasPrefix(rest, "[[") && strings.HasSuffix(rest, "]]") {
		links := wikilink.FindAllStringSubmatch(rest, -1)
		if len(links) > 0 {
			out := make([]string, 0, len(links))
			for _, link := range links {
				out = append(out, strip("[["+link[1]+"]]"))
			}
			return out
		}
	}
	if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
		parts := splitOutsideQuotes(rest[1 : len(rest)-1])
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			out = append(out, strip(part))
		}
		return out
	}
	return []string{strip(rest)}
}

// blockItems returns the lines of a block-form declaration, walking from just
// past the `goals:` key.
//
// A line walk rather than a regex over the whole block, for two measured reasons:
// the block can end mid-line (a caller slicing frontmatter by its `---`
// delimiter hands over a value whose last line carries no trailing newline), and
// a blank line does not end the block (YAML permits one between the key and its
// items). The walk stops at the first line that is neither blank nor a `- ` item,
// which is where a following frontmatter key begins.
func blockItems(remainder string) []string {
	out := make([]string, 0, 4)
	for _, line := range splitLines(remainder) {
		stripped := strings.TrimSpace(line)
		// A blank line and a full-line comment both sit INSIDE a block rather than
		// ending it. A full-line comment is DROPPED, not kept for the caller —
		// keeping it let a column-0 `# note` survive stripComment and be reported as
		// a goal the file does not carry.
		if stripped == "" {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(stripped, "#") {
			continue
		}
		if !blockItem.MatchString(line) {
			break
		}
		out = append(out, line)
	}
	return out
}

// splitLines splits on LF, trimming a trailing CR, which is the line-boundary set
// that matters for frontmatter.
//
// It reproduces Python's str.splitlines() on the two shapes that reach it: an
// empty string is NO lines, and a trailing newline does not produce a trailing
// empty one. strings.Split alone gets both wrong — `""` becomes `[""]` and
// `"a\n"` becomes `["a", ""]` — which hands blockItems a phantom blank line the
// Python never sees. The phantom is harmless at GoalNames (an empty item is
// filtered out) but it is a real divergence at the helper, and the helper is
// what this package's parity fixture asserts.
func splitLines(value string) []string {
	if value == "" {
		return nil
	}
	lines := strings.Split(value, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for index, line := range lines {
		lines[index] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// headBefore returns text before the first occurrence of sep, or text when sep is
// absent.
func headBefore(text, sep string) string {
	if index := strings.Index(text, sep); index >= 0 {
		return text[:index]
	}
	return text
}

// isSpaceTab reports whether b is a space or tab.
func isSpaceTab(b byte) bool { return b == ' ' || b == '\t' }

// contains reports whether values holds target.
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
