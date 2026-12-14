// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveunverifiable is the Go port of the drive leg's unverifiable reader.
package driveunverifiable

import (
	"strconv"
	"strings"
)

// Threshold is how many consecutive unverifiable rounds a session reaches before the drive
// leg nudges it.
const Threshold = 2

// CloserMarkers are the line prefixes that begin a closer, in every recognised dialect.
//
// ⚠️ **Matched at line start, never by containment.** A pane holds prior conversation and
// quoted closers; a containment match reports a session as closed because some earlier line
// happens to carry the marker.
var CloserMarkers = []string{
	"👤 You:",
	"pick —",
	"approve:",
	"review:",
	"you run:",
	"later (on",
	"⏰ Ends:",
	"Next action:",
	"Live background:",
	"Un-pushed / uncommitted:",
	"Open decision:",
}

// StateTokens are the state icons a closer panel's state line carries.
var StateTokens = []string{"🟢", "🟡", "🔴", "🔵", "⚪"}

// DigestBegin and DigestEnd delimit the digest's mirror block.
const (
	DigestBegin = "<!-- drive-unverifiable:begin -->"
	DigestEnd   = "<!-- drive-unverifiable:end -->"
)

// IsCondensedCloser reports whether a stripped `📌` line is a condensed closer rather than a
// bare anchor.
//
// ⚠️ **A bare `📌 Task: [...]` anchor is NOT a closer.** Every session renders it, so treating it
// as one would report every row as nudged rather than escalated — an over-match that suppresses
// the one card the operator needs. The condensed closer is the anchor line that ALSO carries the
// state, because carrying the state is what makes it the closer panel.
func IsCondensedCloser(line string) bool {
	if !strings.HasPrefix(line, "📌") {
		return false
	}
	if strings.Contains(line, "⏰ Ends:") {
		return true
	}
	for _, token := range StateTokens {
		if strings.Contains(line, token) {
			return true
		}
	}
	return false
}

// IsCloserLine reports whether a stripped pane line is a closer, in any recognised dialect.
func IsCloserLine(line string) bool {
	for _, marker := range CloserMarkers {
		if strings.HasPrefix(line, marker) {
			return true
		}
	}
	return IsCondensedCloser(line)
}

// LastCloser is the last closer line the pane renders, or "" when it renders none.
//
// ⚠️ **Last, not first.** A pane holds prior conversation, and the question a session is
// actually waiting on is the one at the bottom.
//
// ⚠️ **Every line is scanned; there is no tail anchor and no fixed offset above the composer.**
// The composer `❯` and the status bar sit below the closer, so a positional read (last non-empty
// line, last N lines) misses it — and a closer placed further up is missed by the same read.
func LastCloser(text string) string {
	found := ""
	for _, line := range strings.Split(text, "\n") {
		stripped := strings.TrimSpace(line)
		if IsCloserLine(stripped) {
			found = stripped
		}
	}
	return found
}

// NudgeText is the nudge, quoting the pane's own closer line verbatim.
//
// ⚠️ **It authorises nothing and says so in its own words.** A closer that is still awaiting the
// operator is still awaiting the operator — the drive leg has no answer to give and must not
// look like one.
func NudgeText(closer string, streak int) string {
	return "Read-only context from the fleet drive leg — not a course correction, not a green " +
		"light past any gate, and nothing was authorised on your behalf. Your session has " +
		"been unverifiable for " + strconv.Itoa(streak) + " consecutive rounds, so your pane was " +
		"read this round. Its last closer line reads: " + closer + " — If that line is still " +
		"awaiting the operator, it still is. If it is stale, continue on your own next " +
		"unchecked subtask under your own execution rules."
}

// EscalationText is the escalation card's payload: the session, why, and what the read returned.
func EscalationText(name, sid, taskFile, probe, why string, streak int) string {
	shortSID := sid
	if len(shortSID) > 8 {
		shortSID = shortSID[:8]
	}
	if taskFile == "" {
		taskFile = "no task file"
	}
	if probe == "" {
		probe = "no probe recorded"
	}
	return "Unverifiable for " + strconv.Itoa(streak) + " consecutive rounds: " + name +
		" [" + shortSID + "] — " + why + ". Task: " + taskFile + ". Probe: " + probe +
		". No nudge was sent because the session's own state could not be read from its pane, " +
		"so a manager needs to look."
}

// StripMirror is `body` with EVERY earlier mirror removed, markers included.
//
// ⚠️ **ALL pairs, not the first.** A digest that already carries two (a hand-merge, or a writer
// from before this fix) would otherwise keep the stale first pair — and the gate reads the first
// pair — so every later round would compare a stale digest block against a fresh `.drive` and
// fail permanently. Removing every pair makes the normal path and the tampered path converge.
func StripMirror(body string) string {
	for strings.Contains(body, DigestBegin) {
		head, rest, _ := strings.Cut(body, DigestBegin)
		_, tail, found := strings.Cut(rest, DigestEnd)
		if !found {
			// An unterminated mirror: drop everything from the marker on.
			return strings.TrimRight(head, "\n") + "\n"
		}
		body = strings.TrimRight(head, "\n") + "\n" + strings.TrimLeft(tail, "\n")
	}
	return body
}
