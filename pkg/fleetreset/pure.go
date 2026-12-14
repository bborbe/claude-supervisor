// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetreset clears a fleet's per-session state.
//
// This is the read-side core of `scripts/fleet-reset.py`: the frontmatter helpers that
// decide which pages are touched and what is removed. The destructive half
// (`stop_sessions`, `_unlink`, `clear_json_dir`) follows with its own seam, so the `.py`
// stays until it lands.
package fleetreset

import (
	"regexp"
	"strings"
)

// LinkKeys are the frontmatter keys whose presence marks a page as linked.
var LinkKeys = []string{"claude_session_id", "metrics_sessions"}

// statusPattern matches a top-level `status:` value.
var statusPattern = regexp.MustCompile(`(?m)^status:\s*(\S+)`)

// SplitFrontmatter returns the frontmatter block and the rest, or nil and the whole text
// when the page carries none.
//
// ⚠️ **The block keeps its leading newline** — reassembling with `"---" + frontmatter +
// rest` reproduces the file byte for byte apart from the edit, which is what lets the
// writer round-trip a page it did not author.
func SplitFrontmatter(text string) (*string, string) {
	if !strings.HasPrefix(text, "---") {
		return nil, text
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return nil, text
	}
	end += 3
	block := text[3:end]
	return &block, text[end:]
}

// FrontmatterStatus is the page's `status:` value, or "" when it declares none.
func FrontmatterStatus(frontmatter string) string {
	match := statusPattern.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return strings.Trim(match[1], `'"`)
}

// HasLinks reports whether the frontmatter carries any of `LinkKeys`.
func HasLinks(frontmatter string) bool {
	for _, key := range LinkKeys {
		if regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `\s*:`).MatchString(frontmatter) {
			return true
		}
	}
	return false
}

// StripKey removes a top-level `key:` and its indented block, leaving every other line
// intact.
//
// ⚠️ **The key must match WHOLE**, not as a prefix: stripping `status` from a page that
// also carries `status_x` must leave `status_x` alone. A prefix match silently deletes a
// field the caller never named.
func StripKey(frontmatter, key string) string {
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `\s*:`)
	lines := strings.Split(frontmatter, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		if pattern.MatchString(lines[i]) {
			i++
			for i < len(lines) && (strings.HasPrefix(lines[i], " ") || strings.HasPrefix(lines[i], "\t")) {
				i++
			}
			i--
			continue
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n")
}
