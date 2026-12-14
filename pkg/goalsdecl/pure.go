// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalsdecl reads a page's `goals:` declaration from frontmatter.
//
// ⚠️ **Every helper here exists because a previous reader silently dropped a goal name**,
// and a dropped name is invisible: the task simply leaves the tracked set with no error.
package goalsdecl

import (
	"regexp"
	"strings"
)

const quotes = "'\""

var (
	wikilink  = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	blockItem = regexp.MustCompile(`^\s*-`)
)

// goalsKey matches the key by LINE, not anywhere in the text.
//
// ⚠️ A bare `strings.Index("goals:")` also matches `note: see goals: [[X]]` and an indented
// `  goals:` — neither of which is the declaration. The Python anchors with `^goals:` under
// re.M, and the anchor is the whole point.
var goalsKey = regexp.MustCompile(`(?m)^goals:(.*)$`)

// empty is every spelling YAML allows for "no value".
var empty = map[string]bool{"": true, "[]": true, "null": true, "~": true}

// GoalNames is every goal name `goals:` declares, in file order, DEDUPLICATED.
//
// ⚠️ **An absent key and every empty spelling return an empty slice** — `goals: []`,
// `goals: null`, `goals: ~` and `goals:` all declare nothing, and returning `[""]` for them
// is a phantom name matching no page.
//
// ⚠️ **YAML's `”` escape is undone on the returned names**, so `- '[[Bob”s goal]]'`
// resolves to `Bob's goal` and matches the page it names. Without it the name resolves to
// nothing, and "no page" is the UNMET direction.
func GoalNames(frontmatter string) []string {
	if frontmatter == "" {
		return []string{}
	}
	match := goalsKey.FindStringSubmatch(frontmatter)
	if match == nil {
		return []string{}
	}
	rest := strings.TrimSpace(stripComment(match[1]))
	var names []string
	if rest != "" && !empty[strings.ToLower(rest)] {
		names = inlineNames(rest)
	} else {
		offset := strings.Index(frontmatter, match[0]) + len(match[0])
		names = blockNames(frontmatter, offset)
	}
	out := []string{}
	for _, name := range names {
		name = strings.ReplaceAll(name, "''", "'")
		// ⚠️ An ITEM can itself spell emptiness — `goals:` then `    - '[]'` is a live
		// marker in the vault, and returning `[]` as a NAME produces a phantom that
		// matches no page. The empty test applies per item, not only to the whole value.
		if name == "" || empty[strings.ToLower(name)] {
			continue
		}
		duplicate := false
		for _, seen := range out {
			if seen == name {
				duplicate = true
				break
			}
		}
		if !duplicate {
			out = append(out, name)
		}
	}
	return out
}

// strip reduces one declaration item to the bare page name, repeating until stable.
//
// ⚠️ A leading `-` is stripped only when it is a LIST MARKER (followed by whitespace or at
// end of string), so a name that legitimately begins with a hyphen survives. The
// alias/heading split applies ONLY inside a wikilink: `[[Page#Heading]]` names `Page`,
// while a bare name carrying `#` or `|` is a name.
func strip(value string) string {
	value = stripComment(value)
	previous := ""
	for previous != value {
		previous = value
		value = strings.TrimSpace(value)
		for strings.HasPrefix(value, "-") && (len(value) == 1 || value[1] == ' ' || value[1] == '\t') {
			value = strings.TrimSpace(value[1:])
		}
		for len(value) >= 2 && value[0] == value[len(value)-1] && strings.ContainsRune(quotes, rune(value[0])) {
			value = strings.TrimSpace(value[1 : len(value)-1])
		}
		if strings.HasPrefix(value, "[[") && strings.HasSuffix(value, "]]") {
			inner := value[2 : len(value)-2]
			if at := strings.IndexByte(inner, '|'); at >= 0 {
				inner = inner[:at]
			}
			if at := strings.IndexByte(inner, '#'); at >= 0 {
				inner = inner[:at]
			}
			value = strings.TrimSpace(inner)
		}
	}
	return value
}

// opensQuote reports whether a quote here OPENS a quoted value rather than being literal.
//
// ⚠️ Only an item-initial quote opens. Toggling on every `'` reads the apostrophe in
// `The Manager Loop's Coverage Step` as an opening quote and merges two names into one.
// "Item-initial" must survive the structure wrapped around the item — a block item arrives
// with `    - ` in front and a flow item with `[` — so markers are stripped first.
func opensQuote(prefix string) bool {
	trimmed := strings.TrimSpace(prefix)
	trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "-"))
	trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "["))
	return trimmed == ""
}

// stripComment drops a YAML inline comment: a `#` preceded by whitespace, outside a quoted
// item and outside a flow list.
func stripComment(value string) string {
	var quote rune
	depth := 0
	runes := []rune(value)
	for index, char := range runes {
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		if strings.ContainsRune(quotes, char) && opensQuote(string(runes[:index])) {
			quote = char
			continue
		}
		if char == '[' {
			depth++
			continue
		}
		if char == ']' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if char == '#' && depth == 0 && (index == 0 || runes[index-1] == ' ' || runes[index-1] == '\t') {
			return strings.TrimRight(string(runes[:index]), " \t")
		}
	}
	return value
}

// splitOutsideQuotes splits on commas that are NOT inside a quoted item.
//
// ⚠️ YAML's doubled `”` is an escaped apostrophe, not a close-then-open: closing at the
// first `'` ends the item early and the comma after it is read as a separator.
func splitOutsideQuotes(text string) []string {
	var parts []string
	var buffer strings.Builder
	var quote rune
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch {
		case quote != 0:
			if quote == '\'' && char == '\'' && index+1 < len(runes) && runes[index+1] == '\'' {
				buffer.WriteString("''")
				index++
				continue
			}
			buffer.WriteRune(char)
			if char == quote {
				quote = 0
			}
		case strings.ContainsRune(quotes, char) && opensQuote(buffer.String()):
			quote = char
			buffer.WriteRune(char)
		case char == ',':
			parts = append(parts, buffer.String())
			buffer.Reset()
		default:
			buffer.WriteRune(char)
		}
	}
	return append(parts, buffer.String())
}

// inlineNames is the names an inline `goals:` value declares.
//
// ⚠️ The leading `[` decides whether to split: a flow list separates items with commas, a
// bare scalar does not — and a scalar may carry a comma of its own, which task and goal
// names in this vault routinely do.
//
// ⚠️ A value that IS a wikilink is not a flow list: `goals: [[X]]` is YAML's inline nested
// list holding one link, and read as a flow list it yields `[X]`, matching no page.
func inlineNames(rest string) []string {
	if strings.HasPrefix(rest, "[[") && strings.HasSuffix(rest, "]]") {
		if links := wikilink.FindAllStringSubmatch(rest, -1); len(links) > 0 {
			names := make([]string, 0, len(links))
			for _, link := range links {
				names = append(names, strip("[["+link[1]+"]]"))
			}
			return names
		}
	}
	if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
		parts := splitOutsideQuotes(rest[1 : len(rest)-1])
		names := make([]string, 0, len(parts))
		for _, part := range parts {
			names = append(names, strip(part))
		}
		return names
	}
	return []string{strip(rest)}
}

// blockNames walks the block-form declaration from just past the `goals:` key.
//
// ⚠️ A line walk, not a regex over the block: the block can END MID-LINE (a caller slicing
// frontmatter by its `---` delimiter hands over a value with no trailing newline, and a
// regex requiring one returns `[]` for the entire block). A blank line does NOT end the
// block, and a full-line comment sits inside it — treating either as a terminator drops
// every item after it.
func blockNames(frontmatter string, after int) []string {
	var out []string
	for _, line := range strings.Split(frontmatter[after:], "\n") {
		stripped := strings.TrimSpace(line)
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
	names := make([]string, 0, len(out))
	for _, line := range out {
		if strings.TrimSpace(line) == "" {
			continue
		}
		names = append(names, strip(line))
	}
	return names
}
