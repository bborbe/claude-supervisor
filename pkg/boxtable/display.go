// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package boxtable is the Go port of `scripts/box-table.py`.
package boxtable

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// VariationSelector16 is zero-width and does not widen the character before it.
const VariationSelector16 = 0xFE0F

// osc8Pattern matches a whole OSC 8 hyperlink sequence.
var osc8Pattern = regexp.MustCompile("\x1b\\]8;;[^\x1b]*\x1b\\\\")

// OSC8Open and OSC8ST are the hyperlink introducer and terminator.
const (
	OSC8Open = "\x1b]8;;"
	OSC8ST   = "\x1b\\"
)

// CharWidth is the display cells occupied by one character.
//
// ⚠️ **A rune, not a string, so the empty case is unrepresentable.** The Python fed the
// character straight to `unicodedata.combining`, which raises on an empty string — a signature
// that cannot express the input cannot be called with it.
//
// ⚠️ **Wide and fullwidth characters occupy 2 cells, not 1.** A rune count or a byte length is
// wrong for every CJK character and every emoji, and the table misaligns silently rather than
// failing.
func CharWidth(r rune) int {
	if r == VariationSelector16 {
		return 0
	}
	if unicode.Is(unicode.Mn, r) {
		// A combining mark adds nothing to the cell count.
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}

// StripOSC8 drops OSC 8 sequences. They are zero-width, so they must never reach a width sum.
func StripOSC8(s string) string { return osc8Pattern.ReplaceAllString(s, "") }

// DisplayWidth is the display width of a string. OSC 8 escapes cost nothing.
func DisplayWidth(s string) int {
	total := 0
	for _, r := range StripOSC8(s) {
		total += CharWidth(r)
	}
	return total
}

// OSC8 wraps text in an OSC 8 hyperlink. Adds zero display width.
func OSC8(text, url string) string {
	if url == "" {
		return text
	}
	return OSC8Open + url + OSC8ST + text + OSC8Open + OSC8ST
}

// Rule is one horizontal separator: each column's width plus its two padding cells.
//
// ⚠️ **The fill is always `─`, never the `mid` argument** — the arguments place the joints, the
// fill is the box-drawing character, which is why `Rule("+","+","+",[3,4])` renders
// `+─────+──────+` rather than anything containing a `+` in the middle of a run.
func Rule(left, mid, right string, widths []int) string {
	parts := make([]string, 0, len(widths))
	for _, w := range widths {
		parts = append(parts, strings.Repeat("─", w+2))
	}
	return left + strings.Join(parts, mid) + right
}
