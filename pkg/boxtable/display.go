// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package boxtable is the Go port of `scripts/box-table.py`.
package boxtable

import (
	"encoding/json"
	"io"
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

// Fmt is one cell: truncated to `w`, padded to `w`, optionally linked.
//
// ⚠️ **The link wraps the visible text only — the padding stays outside it**, so the escape
// bytes never enter a width sum and a click on the trailing padding does nothing.
//
// ⚠️ **Truncation reserves one cell for the ellipsis** (`w-1`), so a truncated cell is exactly
// `w` wide rather than `w+1`.
func Fmt(s string, w int, url string) string {
	s = StripOSC8(s)
	if DisplayWidth(s) > w {
		var out strings.Builder
		used := 0
		for _, r := range s {
			if used+CharWidth(r) > w-1 {
				break
			}
			out.WriteRune(r)
			used += CharWidth(r)
		}
		s = out.String() + "…"
	}
	pad := strings.Repeat(" ", w-DisplayWidth(s))
	if pad == "" && w-DisplayWidth(s) < 0 {
		pad = ""
	}
	if url != "" {
		return OSC8(s, url) + pad
	}
	return s + pad
}

// Line is one table row: `│ cell │ cell │`.
//
// `firstURL` overrides the first cell's link. ⚠️ **The Session cell holds a NAME in the fleet
// table** — the operator-facing label, the thing `/rename` changes — so it cannot be resolved
// from its own text and the producer supplies the id instead. Every other cell keeps the
// whole-cell-token behaviour, so the manager tables sharing this renderer are unaffected.
func Line(vals []string, widths []int, firstURL *string, cellURL func(string) string) string {
	cells := make([]string, 0, len(vals))
	for i, v := range vals {
		if i >= len(widths) {
			break
		}
		url := ""
		if i == 0 && firstURL != nil {
			url = *firstURL
		} else if cellURL != nil {
			url = cellURL(v)
		}
		cells = append(cells, Fmt(v, widths[i], url))
	}
	return "│ " + strings.Join(cells, " │ ") + " │"
}

// Doc is the table's input.
type Doc struct {
	Header []string
	Rows   [][]string
	// Widths defaults to 20 per column when empty.
	Widths []int
	// URLs is parallel to Rows: each row's session-id prefix, or nil for a group header.
	//
	// ⚠️ **Optional, so every existing producer keeps working** — without it the Session cell
	// falls back to the `[sid8]` whole-cell rule.
	URLs []*string
}

// Render is the whole box as one string.
//
// ⚠️ **The header row is never linked.** It is labels, never session references, so a link there
// would point at whatever the label text happened to resemble.
func Render(doc Doc, link bool, jumpURL func(string) string, cellURL func(string) string) string {
	widths := doc.Widths
	if len(widths) == 0 {
		widths = make([]int, len(doc.Header))
		for i := range widths {
			widths[i] = 20
		}
	}
	out := []string{
		Rule("┌", "┬", "┐", widths),
		Line(doc.Header, widths, nil, nil),
		Rule("├", "┼", "┤", widths),
	}
	for i, row := range doc.Rows {
		var firstURL *string
		if link && i < len(doc.URLs) && doc.URLs[i] != nil && jumpURL != nil {
			resolved := jumpURL(*doc.URLs[i])
			firstURL = &resolved
		}
		var cell func(string) string
		if link {
			cell = cellURL
		}
		out = append(out, Line(row, widths, firstURL, cell))
	}
	out = append(out, Rule("└", "┴", "┘", widths))
	return strings.Join(out, "\n")
}

// NoLinksEnv disables hyperlinks.
const NoLinksEnv = "BOX_TABLE_NO_LINKS"

// unlinked are the values that turn links off.
var unlinked = []string{"1", "true", "yes", "on"}

// sessionCellPattern matches a cell that is exactly a `[sid8]` token.
var sessionCellPattern = regexp.MustCompile(`^\[([0-9a-fA-F]{6,8})\]$`)

// LinksEnabled reports whether hyperlinks should be rendered.
func LinksEnabled(env func(string) string) bool {
	value := strings.ToLower(strings.TrimSpace(env(NoLinksEnv)))
	for _, off := range unlinked {
		if value == off {
			return false
		}
	}
	return true
}

// CellURL is the jump URL for a cell, or "" — only `[<sid8>]`-shaped cells are ever linked.
//
// ⚠️ **The match is on the whole stripped cell**, not a substring: a cell that merely contains a
// bracketed id is not a session reference, and linking it would send the operator to a tab that
// has nothing to do with the row.
func CellURL(value string, link bool, jumpURL func(string) string) string {
	if !link || jumpURL == nil {
		return ""
	}
	match := sessionCellPattern.FindStringSubmatch(strings.TrimSpace(StripOSC8(value)))
	if match == nil {
		return ""
	}
	return jumpURL(match[1])
}

// WeztermDirs are the directories a resolver child needs on PATH.
var WeztermDirs = []string{"/Applications/WezTerm.app/Contents/MacOS"}

// ChildEnv is the caller's environment plus WezTerm's own directory, when it exists.
func ChildEnv(environ map[string]string, dirExists func(string) bool) map[string]string {
	out := make(map[string]string, len(environ)+1)
	for k, v := range environ {
		out[k] = v
	}
	var extra []string
	for _, dir := range WeztermDirs {
		if dirExists(dir) {
			extra = append(extra, dir)
		}
	}
	if len(extra) > 0 {
		path := out["PATH"]
		if path != "" {
			path += ":"
		}
		out["PATH"] = path + strings.Join(extra, ":")
	}
	return out
}

// SessionPane is one row of the service's session→pane answer.
type SessionPane struct {
	SessionID string
	Pane      string
}

// PaneFor is the live pane for a session-id prefix, or "" — the endpoint's answer, no spawn.
//
// ⚠️ **An ambiguous prefix resolves to "" rather than the first match:** two sessions sharing a
// prefix are not interchangeable, and a guessed pane links the operator to the wrong tab. A
// failed read is "" too, which is what keeps a dead link impossible.
//
// ⚠️ **This rule is deliberately duplicated from `pkg/driveunverifiable`** — both read
// `/api/1.0/who-needs-me` and both must apply the same ambiguity test. If they ever need to
// diverge, the divergence is the signal that one of them is wrong.
func PaneFor(sessions []SessionPane, sid8 string) string {
	hits := make([]string, 0, 2)
	for _, row := range sessions {
		if !strings.HasPrefix(row.SessionID, sid8) {
			continue
		}
		if pane := strings.TrimSpace(row.Pane); pane != "" {
			hits = append(hits, pane)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return ""
}

// JumpDeps are the two hops `JumpURL` needs.
type JumpDeps struct {
	// PaneFor resolves a session prefix to a live pane.
	PaneFor func(sid8 string) string
	// Run invokes jump-link.py and returns its stdout, exit code and error.
	Run func(paneID string) (stdout string, code int, err error)
	// Cache memoises the answer per session prefix; nil means no caching.
	Cache map[string]string
}

// JumpURL is the jump URL for a session prefix, or "" when nothing resolves.
//
// Two hops, because neither side does both: `PaneFor` asks the service for the live pane — the
// only sound join, since the session registry carries no pane field and a title join breaks on
// `/rename` — and `jump-link.py` turns a pane into the URL the jump server accepts.
//
// ⚠️ **Only an `http://` or `https://` result becomes a hyperlink.** `jump-link.py` prints its
// `/supervisor:jump <pane>` fallback when the server or the token is missing, and that is a
// *command*, not a URI — turning it into a hyperlink would render an unclickable instruction as
// a dead link.
//
// ⚠️ **Every failure returns "" rather than raising**, so a cell that cannot be linked renders as
// the plain text it was before this existed.
func JumpURL(sid8 string, deps JumpDeps) string {
	if deps.Cache != nil {
		if cached, ok := deps.Cache[sid8]; ok {
			return cached
		}
	}
	url := ""
	if deps.PaneFor != nil && deps.Run != nil {
		if paneID := deps.PaneFor(sid8); isDigits(paneID) {
			if out, code, err := deps.Run(paneID); err == nil && code == 0 {
				trimmed := strings.TrimSpace(out)
				if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
					url = trimmed
				}
			}
		}
	}
	if deps.Cache != nil {
		deps.Cache[sid8] = url
	}
	return url
}

// isDigits reports whether s is a non-empty run of ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Main renders the box read from `stdin`.
//
// `deps` carries the two hops a cell link needs. A nil `PaneFor` renders the table with no
// hyperlinks at all, which is the honest degradation rather than a link that goes nowhere.
func Main(stdin io.Reader, stdout io.Writer, env func(string) string, deps JumpDeps) int {
	raw, err := io.ReadAll(io.LimitReader(stdin, 16<<20))
	if err != nil {
		return 1
	}
	var doc Doc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 1
	}
	link := LinksEnabled(env) && deps.PaneFor != nil
	var cellURL func(string) string
	var jump func(string) string
	if link {
		jump = func(sid8 string) string { return JumpURL(sid8, deps) }
		cellURL = func(value string) string { return CellURL(value, true, jump) }
	}
	_, _ = io.WriteString(stdout, Render(doc, link, jump, cellURL)+"\n")
	return 0
}
