// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// composerState is what a tab session's input box holds.
type composerState string

const (
	// composerEmpty is an input box without a draft. A dim suggestion and the
	// TUI's own hints count as empty.
	composerEmpty composerState = "empty"
	// composerText is an input box holding a draft.
	composerText composerState = "text"
	// composerDialog is a menu or prompt that owns the next key. It is its own
	// state because its selected row carries the prompt glyph (`❯ 1. Yes`): read
	// as a draft, an Enter would choose an option nobody chose.
	composerDialog composerState = "dialog"
	// composerUnknown is a screen without an input box. Never treated as empty.
	composerUnknown composerState = "unknown"
)

const (
	// composerScanLines is how far above the bottom the input box is looked for.
	// It is generous because the status panel under the box grows with the task
	// list; what permits a key is Live, not this bound.
	composerScanLines = 40
	// composerLiveRows is how many rows may sit under the box's rule.
	composerLiveRows = 12
	// composerMenuLines is how far a menu's footer or second option may be from
	// its selected row.
	composerMenuLines = 12
	// composerPadding is what the TUI pads a row with: spaces and U+00A0.
	composerPadding = " \u00a0"
	// composerHintPrefix opens the TUI's mode hints (`⏵⏵ auto mode on`), which it
	// may draw indented right under the draft, like a wrapped row.
	composerHintPrefix = "⏵⏵ "
)

// composerPlaceholders are hints the TUI draws at normal weight in an empty box.
// Only strings captured from a live session belong here.
var composerPlaceholders = []string{
	"Press up to edit queued messages",
	`Try "edit <filepath> to…"`,
}

// menuFooterHints are the key hints that end a menu, in lower case.
var menuFooterHints = []string{"enter to select", "enter to confirm", "space to toggle"}

// composerMenuRow matches one numbered option. RE2's `\s` is ASCII only, so the
// non-breaking space is named.
var composerMenuRow = regexp.MustCompile(`^\d+\.[\s\x{00a0}]`)

// composerObservation is one reading of the input box.
type composerObservation struct {
	State composerState
	// Rows are the draft's rows as drawn, set only for composerText.
	Rows []string
	// Live reports that the box is drawn at the bottom of the screen, above its
	// rule. An echoed prompt further up looks like a box and is not one, so
	// without Live no key may be sent.
	Live bool
}

// holds reports whether the box holds exactly text.
//
// The comparison is per row and byte-exact. Two things are not visible on a
// screen and are allowed for: the one space a terminal drops where it wraps, and
// white space at either end of a line. Ignoring all white space instead would make
// `donotrun` equal to `do not run`.
func (o composerObservation) holds(text string) bool {
	if o.State != composerText {
		return false
	}
	rest := text
	for index, row := range o.Rows {
		next, newLine := strings.CutPrefix(strings.TrimLeft(rest, " "), "\n")
		switch {
		case index > 0 && newLine:
			rest = next
			if row != "" {
				rest = strings.TrimLeft(rest, " ")
			}
		case index > 0 && !strings.HasPrefix(rest, row):
			rest = strings.TrimPrefix(rest, " ")
		}
		// A terminal does not wrap to or from an empty row, only a line break does.
		empty := row == "" || index > 0 && o.Rows[index-1] == ""
		if empty && !newLine || !strings.HasPrefix(rest, row) {
			return false
		}
		rest = rest[len(row):]
	}
	return strings.TrimRight(rest, " \n") == ""
}

// observeComposer classifies the input box on a captured screen. The capture must
// carry its escape sequences: a suggestion differs from a draft only by being dim.
//
// Ported from attention-controller's pane carrier, which types into the same
// boxes; each rule below was added there after a delivery went wrong.
func observeComposer(screen string) composerObservation {
	lines, drafts := splitScreen(screen)
	at := -1
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-composerScanLines; i-- {
		if strings.HasPrefix(lines[i], promptGlyph) {
			at = i
			break
		}
	}
	if at < 0 {
		return composerObservation{State: composerUnknown}
	}
	// A suggestion of several words is dim, but the spaces between the words are
	// not. What is left of such a row once the dim text is gone is no draft.
	if draft := composerContent(drafts[at]); draft != composerContent(lines[at]) &&
		strings.TrimSpace(draft) == "" {
		drafts[at] = promptGlyph
	}
	rows := composerRows(drafts, at)
	live := composerIsLive(lines, at+len(rows))
	// The footer is looked for below the draft's own rows: a draft may quote one.
	if hasMenuFooter(lines, at+len(rows)) || isMenuSelection(rows[0], lines) ||
		hasMenuBelow(lines, at+len(rows)) {
		return composerObservation{State: composerDialog, Live: live}
	}
	content := strings.Join(rows, "")
	if content == "" || isComposerPlaceholder(content) {
		return composerObservation{State: composerEmpty, Live: live}
	}
	return composerObservation{State: composerText, Rows: rows, Live: live}
}

// composerContent strips the glyph and the one padding character after it. Only
// one: a draft may start with, or consist of, spaces.
func composerContent(line string) string {
	content := strings.TrimPrefix(line, promptGlyph)
	if rest, ok := strings.CutPrefix(content, "\u00a0"); ok {
		return rest
	}
	return strings.TrimPrefix(content, " ")
}

// composerRows returns the draft's rows, the glyph's row first.
//
// Only indented rows continue a draft. A suggestion, a footer and a status row
// start at column 0. An empty row belongs to it when another row of the draft
// follows, and is dropped at the end.
func composerRows(lines []string, at int) []string {
	first := composerContent(lines[at])
	// Never trimmed down to nothing: a draft of one space is a draft.
	if trimmed := strings.TrimRight(first, composerPadding); trimmed != "" {
		first = trimmed
	}
	rows := []string{first}
	for _, line := range lines[at+1:] {
		row := strings.TrimRight(line, composerPadding)
		content := strings.TrimLeft(row, " \t")
		if row != "" && (content == row || isComposerRule(content) ||
			strings.HasPrefix(content, composerHintPrefix)) {
			break
		}
		rows = append(rows, content)
	}
	for len(rows) > 1 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	return rows
}

// composerIsLive reports whether the rows from `from` on are what the TUI draws
// under its input box: the rule, then a short status panel. The bound counts from
// the rule, because a long draft has many rows of its own.
func composerIsLive(lines []string, from int) bool {
	below := 0
	seenRule := false
	for _, line := range lines[min(from, len(lines)):] {
		row := strings.TrimSpace(line)
		switch {
		case row == "":
		case seenRule:
			below++
		case isComposerRule(row):
			seenRule = true
		case !strings.HasPrefix(row, composerHintPrefix):
			return false
		}
	}
	return seenRule && below <= composerLiveRows
}

func isComposerRule(row string) bool {
	return row != "" && strings.Trim(row, "─═") == ""
}

func isComposerPlaceholder(content string) bool {
	for _, placeholder := range composerPlaceholders {
		if content == placeholder {
			return true
		}
	}
	return false
}

// hasMenuFooter looks for a menu's key hint. The comparison ignores case: Claude
// Code 2.1.341 changed the footer to lower case.
func hasMenuFooter(lines []string, from int) bool {
	for i := from; i < len(lines) && i <= from+composerMenuLines; i++ {
		row := strings.ToLower(lines[i])
		for _, hint := range menuFooterHints {
			if strings.Contains(row, hint) {
				return true
			}
		}
	}
	return false
}

// hasMenuBelow looks for a menu drawn under an input box that is still shown: a
// selected, numbered option. The next key belongs to that menu, however empty the
// box above it is.
func hasMenuBelow(lines []string, from int) bool {
	for _, line := range lines[min(from, len(lines)):] {
		option, selected := strings.CutPrefix(strings.TrimLeft(line, composerPadding), promptGlyph)
		if selected && composerMenuRow.MatchString(strings.TrimLeft(option, composerPadding)) {
			return true
		}
	}
	return false
}

// isMenuSelection reports whether the glyph's row is a menu's selected option. One
// numbered row is not enough, a draft may read `1. Rebase`; a menu draws two.
func isMenuSelection(content string, lines []string) bool {
	if !composerMenuRow.MatchString(content) {
		return false
	}
	options := 0
	for _, line := range lines[max(0, len(lines)-composerMenuLines):] {
		row := strings.TrimSpace(strings.TrimPrefix(line, promptGlyph))
		if composerMenuRow.MatchString(row) {
			options++
		}
	}
	return options >= 2
}

// splitScreen splits a capture into rows twice: every visible character, and the
// same rows without dim text. A terminal keeps its attributes over a line break,
// so dim is tracked across rows.
//
// The TUI draws the spaces between words as horizontal cursor moves, so those are
// turned back into spaces; dropping them would join the words.
func splitScreen(screen string) ([]string, []string) {
	split := &screenSplitter{}
	position := 0
	for _, escape := range ansiEscape.FindAllStringIndex(screen, -1) {
		split.plain(screen[position:escape[0]])
		split.escape(screen[escape[0]:escape[1]])
		position = escape[1]
	}
	split.plain(screen[position:])
	split.endRow()
	return split.lines, split.drafts
}

type screenSplitter struct {
	lines, drafts []string
	line, draft   strings.Builder
	dim           bool
	column        int
}

func (s *screenSplitter) endRow() {
	s.lines = append(s.lines, s.line.String())
	s.drafts = append(s.drafts, s.draft.String())
	s.line.Reset()
	s.draft.Reset()
	s.column = 0
}

func (s *screenSplitter) write(text string) {
	s.line.WriteString(text)
	if !s.dim {
		s.draft.WriteString(text)
	}
}

// plain adds text without known escape sequences. A two-byte escape the pattern
// does not name (`ESC 7`, `ESC =`), which a raw capture carries, is skipped whole.
func (s *screenSplitter) plain(text string) {
	escaped := false
	for _, r := range text {
		switch {
		case escaped:
			escaped = false
		case r == 0x1b:
			escaped = true
		case r == '\n':
			s.endRow()
		case r == '\r':
		case r == '\t':
			s.write("\t")
			s.column = (s.column/8 + 1) * 8
		default:
			s.write(string(r))
			s.column += cellWidth(r)
		}
	}
}

// escape applies the three sequences that matter here: attributes, and the two
// forward cursor moves. A move backwards writes nothing.
func (s *screenSplitter) escape(sequence string) {
	target := s.column
	switch {
	case !strings.HasPrefix(sequence, "\x1b["):
		return
	case strings.HasSuffix(sequence, "m"):
		s.dim = applySGR(sgrAttrs(sequence), s.dim)
	case strings.HasSuffix(sequence, "G"):
		target = csiCount(sequence) - 1
	case strings.HasSuffix(sequence, "C"):
		target = s.column + csiCount(sequence)
	}
	if target > s.column {
		s.write(strings.Repeat(" ", target-s.column))
		s.column = target
	}
}

// csiCount returns a sequence's first parameter; missing, zero and malformed ones
// mean 1.
func csiCount(sequence string) int {
	parameters := sequence[len("\x1b[") : len(sequence)-1]
	first, _, _ := strings.Cut(parameters, ";")
	count, err := strconv.Atoi(first)
	if err != nil || count <= 0 {
		return 1
	}
	return count
}

// cellWidth is how many terminal cells a rune fills.
func cellWidth(r rune) int {
	if unicode.IsControl(r) || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}
