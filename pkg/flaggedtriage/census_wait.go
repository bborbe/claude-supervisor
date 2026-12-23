// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// censusWaiting is the wait the daemon's `waiting_on` reports for a held row.
type censusWaiting struct {
	text     waitText
	prURL    string
	cardID   string
	blockers []string
	until    string
	// parked says the summary quotes what the session waits on. Any other summary
	// is the daemon's own sentence about the hold.
	parked bool
}

// prose is what the wait says beyond its structured fields. A deadline still ahead
// is part of it: the end of a reference does not end the deadline.
func (w censusWaiting) prose() string {
	text := w.until
	if w.parked {
		text += " " + w.text.wording()
	}
	return text
}

// eventBoilerplateRe is the daemon's frame around a quoted closer. Its own
// "released 1h0m0s after …" would otherwise read as an outside event.
var eventBoilerplateRe = regexp.MustCompile(
	`^parked on an event with no deadline \(released \S+ after first sighting\)(?::\s*)?`)

// boundedBoilerplateRe is the same frame's tail on a pull request park.
var boundedBoilerplateRe = regexp.MustCompile(`\s*\(released \S+ after first sighting at the latest\)$`)

// censusWait returns the wait in the row's `waiting_on`, and whether it is one.
//
// Not every summary is a wait: "session … still live" and "no progress since …"
// describe the hold, not what the row waits on, and count only when they carry a
// card, a pull request, a blocker or a deadline to probe.
func censusWait(entry pkg.OpenableEntry) (censusWaiting, bool) {
	on := entry.WaitingOn
	if on == nil {
		return censusWaiting{}, false
	}
	parked := strings.HasPrefix(entry.Reason, "parked-") ||
		strings.HasPrefix(entry.Reason, string(pkg.ParkedNoDeclaration))
	if !parked && on.PRURL == "" && on.CardID == "" && len(on.Blockers) == 0 && on.Until == "" {
		return censusWaiting{}, false
	}
	text := eventBoilerplateRe.ReplaceAllString(on.Summary, "")
	text = boundedBoilerplateRe.ReplaceAllString(text, "")
	wait := waitText{Source: "census waiting_on"}
	if cut, ok := strings.CutSuffix(text, "…"); ok {
		// The last word is a fragment: `o/r#22` may have been `o/r#2257`.
		wait.Cut = true
		wait.Full = oneLine(text)
		text = cut[:strings.LastIndex(cut, " ")+1]
	}
	if text = oneLine(text); text == "" {
		text = noWaitText
	}
	wait.Clause = text
	if !wait.Cut {
		wait.Full = text
	}
	return censusWaiting{
		text: wait, prURL: on.PRURL, cardID: on.CardID, blockers: on.Blockers, until: on.Until,
		parked: parked,
	}, true
}
