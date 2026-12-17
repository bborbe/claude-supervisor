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
//
// ⚠️ Python's `\w` and `\s` are Unicode-aware while Go's are ASCII-only, so the literal
// `[^\w\s-]` diverged on non-ASCII letters ("café"), Unicode spaces (U+00A0) and symbols.
// Spell out Python's sets: `\w` is L* + N* + underscore, and `\s` is ASCII whitespace
// (including \v), \x1c-\x1f, \x85 and Unicode Z*.
var glyphs = regexp.MustCompile(`[^\p{L}\p{N}_\t\n\v\f\r \x1c-\x1f\x85\p{Z}-]`)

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

// Verdict is a pane's footer state — THREE answers, not two.
//
// ⚠️ **Unreadable is not "no footer".** A pane whose screen cannot be read has not been
// proven footer-free, and rendering it as `false` would turn a broken mux socket into a
// clean bill.
type Verdict int

const (
	// NoFooter means the screen was read and carries no footer line.
	NoFooter Verdict = iota
	// HasFooter means a line begins with a strict footer token.
	HasFooter
	// Unreadable means the screen could not be read at all.
	Unreadable
)

// ScanPane is a pane's footer verdict from its screen lines.
//
// ⚠️ `nil` lines mean UNREADABLE, never "empty screen" — the three-answer contract the
// caller depends on.
func ScanPane(lines []string, readable bool) Verdict {
	if !readable {
		return Unreadable
	}
	if FooterInLines(lines) {
		return HasFooter
	}
	return NoFooter
}

// SweepRow is one manager pane's result.
type SweepRow struct {
	SessionID string
	Name      string
	PaneID    string
	Footer    Verdict
}

// Sweep is one row per manager pane, plus the count of unreadable ones.
//
// ⚠️ **A nil pane list means REFUSE, not an empty sweep.** An empty sweep and a broken mux
// socket render identically, and only one of them is a clean bill — so the caller must be
// able to tell them apart.
func Sweep(panes []SweepRow, read func(paneID string) ([]string, bool)) ([]SweepRow, int, bool) {
	if panes == nil {
		return nil, 0, false
	}
	rows := make([]SweepRow, 0, len(panes))
	unreadable := 0
	for _, pane := range panes {
		lines, ok := read(pane.PaneID)
		verdict := ScanPane(lines, ok)
		if verdict == Unreadable {
			unreadable++
		}
		rows = append(rows, SweepRow{
			SessionID: pane.SessionID, Name: pane.Name,
			PaneID: pane.PaneID, Footer: verdict,
		})
	}
	return rows, unreadable, true
}

// SelfTest runs both controls and returns whether they all hold, plus the report lines.
//
// ⚠️ **A probe that has never been red is not known to be capable of red**, so the
// positive control is asserted FIRST and the negative one is not optional: it pins the
// exact string that produced the 2026-10-16 false report. A test that used a synthetic
// negative would not have caught the real one.
func SelfTest() (bool, []string) {
	var out []string
	ok := true

	positive := []string{
		"some ordinary pane text",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}
	got := FooterInLines(positive)
	out = append(out, "  positive control (a rendered footer)      -> "+
		boolText(got)+"  (must be True)")
	ok = ok && got

	negative := []string{
		NeverAToken,
		"⏵⏵ auto mode on · " + NeverAToken + " · esc to interrupt",
	}
	got = FooterInLines(negative)
	out = append(out, "  negative control (bare tool name only)    -> "+
		boolText(got)+"  (must be False)")
	ok = ok && !got

	// ⚠️ The containment trap, pinned directly: the token present MID-line is content,
	// not a render. This is the 2026-10-03 measurement, in one line.
	midLine := []string{"the runbook says Enter to select is the question-modal anchor"}
	got = FooterInLines(midLine)
	out = append(out, "  mid-line token (prose about a modal)      -> "+
		boolText(got)+"  (must be False)")
	ok = ok && !got

	empty := FooterInLines(nil)
	out = append(out, "  empty screen                              -> "+
		boolText(empty)+"  (must be False)")
	ok = ok && !empty
	return ok, out
}

// boolText renders a bool the way Python's f-string does.
func boolText(value bool) string {
	if value {
		return "True"
	}
	return "False"
}
