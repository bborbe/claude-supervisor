// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ReadDiskPage reads one goal or topic page from a vault on disk into the
// document shape the index serves.
//
// ⚠️ Fixture-only. The daemon reads through SubjectSource; this exists so test
// fakes and fixtures can drive a vault they just wrote, without a server. Wiring
// it into production would restore the disk read and the client-side parse this
// row removed.
func ReadDiskPage(vault, relPath string) (PageDocument, bool, error) {
	raw, err := os.ReadFile(filepath.Join(vault, filepath.FromSlash(relPath)))
	if err != nil {
		if os.IsNotExist(err) {
			return PageDocument{}, false, nil
		}
		return PageDocument{}, false, err
	}
	text := string(raw)
	frontmatter := diskFrontmatter(text)
	runningRaw, runningSet := frontmatter["running"]
	return PageDocument{
		Frontmatter: frontmatter,
		Status:     scalarString(frontmatter["status"]),
		Running:    diskBool(runningRaw),
		RunningSet: runningSet,
		Body:       bodyAfterFence(text),
		Members:    membersOfBody(text),
	}, true, nil
}

// diskBool reads a fixture frontmatter scalar the way vault-api's GetBool does:
// `true` and `yes` (case-insensitive) are true, everything else false.
func diskBool(value any) bool {
	text, _ := value.(string)
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "true", "yes":
		return true
	}
	return false
}

// diskFrontmatter reads the frontmatter block's scalar keys.
//
// A deliberately shallow parse: it is a fixture reader, and every consumer in
// this package reads only scalars. A nested block is skipped rather than
// mis-parsed.
func diskFrontmatter(text string) map[string]any {
	out := map[string]any{}
	block, ok := SplitFrontmatter(text)
	if !ok {
		return out
	}
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if key == "" || value == "" {
			continue
		}
		out[key] = strings.Trim(value, `'"`)
	}
	return out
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

// plainItemRe matches any bullet's text, so the three member shapes can be
// reduced after the checkbox and strikethrough filters.
var plainItemRe = regexp.MustCompile(`^\s*-\s+(.+)$`)

// membersOfBody parses a `## Goals` section the way the index does: a wikilink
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
