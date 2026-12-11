// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package ownership holds the ownership readers ported from scripts/owner.py.
package ownership

import (
	"regexp"
	"strings"
)

// Frontmatter returns the page's frontmatter block, or "" when it has none.
func Frontmatter(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	idx := strings.Index(text[3:], "\n---")
	if idx == -1 {
		return ""
	}
	return text[3 : 3+idx]
}

// emptyIDs is every spelling of "no id recorded", compared case-insensitively.
var emptyIDs = map[string]struct{}{
	"":     {},
	"[]":   {},
	"null": {},
	"~":    {},
}

// Scalar returns one frontmatter scalar, or "".
//
// [ \t]* and never \s*: \s matches the newline, so an EMPTY value would make the pattern
// swallow the line break and return the NEXT key's line as this key's value — a page
// carrying `claude_session_id:` with no id would read as having one.
func Scalar(fm string, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(match[1]), `"'`)
}

// PageSessionID returns the manager a goal, topic or task page records, or "".
//
// Every spelling of "no id" is "" here, and this is the only place that decides it:
// Scalar returns the literal text after the colon, so `claude_session_id: null` arrives as
// four non-empty characters. The fold lives here and never inside Scalar, because Scalar
// reads every key on the page and `defer_date: null` must keep reaching the defer reader as
// the unreadable value that parks a row, not as "no defer".
func PageSessionID(fm string) string {
	value := strings.TrimSpace(Scalar(fm, "claude_session_id"))
	if _, empty := emptyIDs[strings.ToLower(value)]; empty {
		return ""
	}
	return value
}
