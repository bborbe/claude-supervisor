// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package menufooter detects a Claude Code menu footer on a pane's visible screen.
package menufooter

import (
	"regexp"
	"strings"
)

// FooterTokens are the strict tokens a footer line begins with.
var FooterTokens = []string{"Enter to select", "Esc to cancel", "Tab to toggle", "Tab to amend"}

// NeverAToken is the token that must NOT be one of them.
//
// ⚠️ Kept as a named constant so the self-test can pin the NEGATIVE direction against the
// exact string that produced the false report.
const NeverAToken = "AskUserQuestion"

// glyphs matches everything that is not a word character, whitespace or hyphen.
var glyphs = regexp.MustCompile(`[^\w\s-]`)

// StripGlyphs is the text without decoration, collapsed — the join `who-needs-me.py` uses.
func StripGlyphs(text string) string {
	cleaned := glyphs.ReplaceAllString(text, " ")
	return strings.ToLower(strings.TrimSpace(strings.Join(strings.Fields(cleaned), " ")))
}

// FooterInLines reports whether any line BEGINS with a strict footer token.
//
// ⚠️ **`HasPrefix`, never `Contains`. The whole instrument is this one word:** a
// containment test is what reported a footer on a pane that merely rendered the phrase in
// prose — and that false positive makes a working pane read as a modal.
func FooterInLines(lines []string) bool {
	for _, line := range lines {
		for _, token := range FooterTokens {
			if strings.HasPrefix(line, token) {
				return true
			}
		}
	}
	return false
}
