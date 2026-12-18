// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"strconv"
	"strings"
)

// PaneCommand is the read the pane line names when a row produced no usable text:
// the claude-wrapper pane text route.
const PaneCommand = "GET /api/1.0/panes/{pane}/text"

// paneLine renders the pane read's line: the route with the pane substituted, or
// the placeholder when no pane resolved.
func paneLine(pane, outcome string) string {
	if pane == "" {
		return PaneCommand + " → " + outcome
	}
	return strings.ReplaceAll(PaneCommand, "{pane}", pane) + " → " + outcome
}

// Action is what the drive leg does with one row.
type Action string

// The three actions a row can reach.
const (
	// ActionNudge means the pane renders a closer, so the session is nudged with its own words.
	ActionNudge Action = "nudge"
	// ActionObservation means no pane resolves at all — nothing to read, nothing the operator
	// could do.
	ActionObservation Action = "observation"
	// ActionEscalation means the pane RESOLVES but no closer can be read from it. That is the
	// case where the manager most needs to know the session could not be read.
	ActionEscalation Action = "escalation"
)

// Decision is one row's action at the threshold.
type Decision struct {
	Action   Action
	Pane     string
	Link     string
	Closer   string
	PaneLine string
	Why      string
	Text     string
}

// Advance is the streak and round for one entry after this round.
//
// ⚠️ **A verdict that is not `unverifiable` RESETS both fields, and that is load-bearing rather
// than tidy.** It is what makes "unverifiable in round 1, verified in round 2" start a fresh run
// at 1 the next time the session goes silent, instead of continuing an old count straight to an
// action.
func Advance(entry, prior map[string]any, ledgerRound, roundTag string) (int, string) {
	if mapString(entry, "verdict") != "unverifiable" {
		return 0, ""
	}
	if ledgerRound != "" && mapString(prior, "unverifiable_round") == ledgerRound {
		return mapInt(prior, "unverifiable_streak") + 1, roundTag
	}
	return 1, roundTag
}

// Decide is one row's action. `pane` is the resolved pane id, or "" when none resolves;
// `paneText` is its text, or nil when the pane exists but could not be read.
//
// ⚠️ **The row's OWN streak is used, never the constant.** Under `>= Threshold` a held-back row
// acts at 3, 4, … and telling it "unverifiable for 2 consecutive rounds" understates how long it
// waited — on the one line a peer reads to decide whether to act.
func Decide(
	sid string,
	entry map[string]any,
	pane string,
	paneText *string,
	link func(pane string) string,
) Decision {
	name := mapString(entry, "name")
	if name == "" {
		name = "?"
	}
	taskFile := trimSpace(mapString(entry, "task_file"))
	probe := mapString(entry, "probe")
	streak := mapInt(entry, "unverifiable_streak")
	if streak == 0 {
		streak = Threshold
	}

	if pane == "" {
		return Decision{
			Action:   ActionObservation,
			PaneLine: paneLine("", "no pane resolved"),
			Why:      "no pane resolves for the session",
		}
	}
	if paneText == nil {
		return Decision{
			Action:   ActionEscalation,
			Pane:     pane,
			Link:     link(pane),
			PaneLine: paneLine(pane, "unreadable"),
			Why:      "the pane exists but could not be read",
			Text: EscalationText(
				name, sid, taskFile, probe, "pane "+pane+" unreadable", streak,
			),
		}
	}
	closer := LastCloser(*paneText)
	if closer == "" {
		return Decision{
			Action:   ActionEscalation,
			Pane:     pane,
			Link:     link(pane),
			PaneLine: paneLine(pane, "read, no closer line"),
			Why:      "the pane renders no closer line",
			Text: EscalationText(
				name, sid, taskFile, probe, "pane "+pane+" renders no closer line", streak,
			),
		}
	}
	return Decision{
		Action:   ActionNudge,
		Pane:     pane,
		Link:     link(pane),
		Closer:   closer,
		PaneLine: paneLine(pane, "read"),
		Text:     NudgeText(closer, streak),
	}
}

// mapString reads a string field, rendering a non-string as empty.
func mapString(m map[string]any, key string) string {
	value, ok := m[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// mapInt reads a numeric field, rendering a non-number as zero.
func mapInt(m map[string]any, key string) int {
	switch value := m[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case string:
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// trimSpace is a local alias so the file reads like the Python.
func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && isSpace(s[start]) {
		start++
	}
	for end > start && isSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

// isSpace reports whether b is ASCII whitespace.
func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
