// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

var (
	gatingHeadingRe = regexp.MustCompile(`^# (Success Criteria|Definition of Done|Completion Gate)\s*$`)
	topHeadingRe    = regexp.MustCompile(`^# `)
	boxRe           = regexp.MustCompile(`^\s*-\s*\[([ /xX])\]`)
	progressRe      = regexp.MustCompile(`(?ms)^#{1,2} Progress\s*$(.*?)(?:^#{1,2} |\z)`)
)

// gatingBoxes counts the open and total boxes under the gating sections. sections
// is 0 when the page has none, which is not the same as having none open.
func gatingBoxes(body string) (open, total, sections int) {
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if topHeadingRe.MatchString(line) {
			inside = gatingHeadingRe.MatchString(line)
			if inside {
				sections++
			}
			continue
		}
		if !inside {
			continue
		}
		if match := boxRe.FindStringSubmatch(line); match != nil {
			total++
			if match[1] == " " || match[1] == "/" {
				open++
			}
		}
	}
	return open, total, sections
}

// unreadWait names a wait of the row that nothing here reads yet, "" when there is
// none. Such a row must stay undecided, whatever else is known about it.
func unreadWait(entry pkg.OpenableEntry, session SessionState, page pkg.VaultWaitPage) string {
	if session.Live && session.Ends != "" {
		return "the session's ⏰ Ends: " + session.Ends
	}
	if on := entry.WaitingOn; on != nil && (strings.HasPrefix(entry.Reason, "parked-") ||
		strings.HasPrefix(entry.Reason, string(pkg.ParkedNoDeclaration)) ||
		on.PRURL != "" || on.CardID != "" || len(on.Blockers) > 0 || on.Until != "") {
		return "census waiting_on: " + on.Summary
	}
	if page.ParkEvent != "" {
		return ""
	}
	for _, match := range progressRe.FindAllStringSubmatch(page.Body, -1) {
		if namesObservable(match[1]) {
			return "the Progress section names something the row may wait on"
		}
	}
	return ""
}
