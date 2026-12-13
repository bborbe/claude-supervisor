// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// plainItemRe matches any bullet's text, so the three member shapes can be
// reduced after the checkbox and strikethrough filters.
var plainItemRe = regexp.MustCompile(`^\s*-\s+(.+)$`)

// diskPages is a PageReader over a vault on disk, for tests that drive a fixture.
//
// It mirrors what vault-api serves: the parsed frontmatter, the body after the
// closing `---` fence, and — for a topic — the members its `## Goals` section
// declares. It exists so the fixture-based tests keep driving a real tree now
// that the package reads pages through an injected reader.
type diskPages struct{ vault string }

func (d diskPages) Page(ctx context.Context, kind, id string) (PageDocument, error) {
	dir := "24 Goals"
	if kind == "topic" {
		dir = "23 Topics"
	}
	raw, err := os.ReadFile(filepath.Join(d.vault, dir, id+".md"))
	if err != nil {
		return PageDocument{}, err
	}
	text := string(raw)
	frontmatter := map[string]any{}
	if fmText, ok := SplitFrontmatter(text); ok {
		// Only the keys the package reads are projected: the fixture reader exists
		// to drive render and subject resolution, not to model the whole page.
		for _, key := range []string{"status", "page_type"} {
			if value := FMScalar(fmText, key); value != "" {
				frontmatter[key] = value
			}
		}
	}
	doc := PageDocument{Frontmatter: frontmatter, Body: bodyAfterFence(text)}
	if kind == "topic" {
		doc.Members = membersOfBody(text)
	}
	return doc, nil
}

// bodyAfterFence returns the markdown after the frontmatter's closing delimiter,
// with the fence and one newline stripped — the shape vault-api's `pageBody`
// produces.
func bodyAfterFence(raw string) string {
	lines := strings.SplitAfter(raw, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != "---" {
		return raw
	}
	offset := len(lines[0])
	for _, line := range lines[1:] {
		offset += len(line)
		if strings.TrimRight(line, "\r\n") == "---" {
			return strings.TrimPrefix(strings.TrimPrefix(raw[offset:], "\r"), "\n")
		}
	}
	return raw
}

// membersOfBody parses a `## Goals` section the way vault-api does: a wikilink
// bullet, a plain-scalar bullet, and a nested item all declare members; a
// struck-through wikilink and a checkbox line do not.
func membersOfBody(raw string) []string {
	loc := goalsHeaderRe.FindStringIndex(raw)
	if loc == nil {
		return []string{}
	}
	section := raw[loc[1]:]
	for _, terminator := range []string{"\n## ", "\n# "} {
		if idx := strings.Index(section, terminator); idx >= 0 {
			section = section[:idx]
		}
	}
	members := make([]string, 0)
	for _, line := range strings.Split(section, "\n") {
		if checkboxRe.MatchString(line) {
			continue
		}
		hit := plainItemRe.FindStringSubmatch(line)
		if hit == nil {
			continue
		}
		text := strings.TrimSpace(hit[1])
		if strings.HasPrefix(text, "~~") {
			continue
		}
		if link := wikilinkRe.FindStringSubmatch(text); link != nil {
			members = append(members, strings.TrimSpace(link[1]))
			continue
		}
		if idx := strings.Index(text, " — "); idx >= 0 {
			text = text[:idx]
		}
		members = append(members, strings.TrimSpace(text))
	}
	return members
}
