// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// waitText is the prose that says what a row waits on.
type waitText struct {
	Text string
	// Source names where it was read, for the evidence.
	Source string
	// Cut says the producer truncated the text, so it is never understood.
	Cut bool
}

// noWaitText is what a brief says when the page names no wait that is still current.
const noWaitText = "no current wait text"

var (
	gatingHeadingRe = regexp.MustCompile(`^# (Success Criteria|Definition of Done|Completion Gate)\s*$`)
	tasksHeadingRe  = regexp.MustCompile(`^# Tasks\s*$`)
	topHeadingRe    = regexp.MustCompile(`^# `)
	boxRe           = regexp.MustCompile(`^\s*-\s*\[([ /xX])\]`)

	// stampRe is the date and time an entry or a day heading starts with.
	stampRe = regexp.MustCompile(`^[\s*_\-#]*(\d{4}-\d{2}-\d{2})?(?:[T ,]*(\d{2}:\d{2})(?::\d{2})?` +
		`(Z|[+-]\d{2}:\d{2})?\b(?: local\b)?)?[\s*_]*[—–:-]*\s*`)
	// watcherRe is a closer's note on the mechanism that watches its wait.
	watcherRe = regexp.MustCompile(`(?i)\s*\((?:watcher|background)\b[^()]*\)[\s.]*$`)
	// boundRe is the one wait on a time that is understood: a window and its end.
	boundRe = regexp.MustCompile(`(?i)^(?:(?:⏰ Ends:|waiting (?:for|on)|parked(?: until| on)?|the|a)\s+)*` +
		`(?:\d+\s*-?\s*(?:h|hours?|d|days?|min|minutes?)\s+)?(?:(?:soak|observation|measuring)\s+)?` +
		`(?:window|soak|observation)\s*(?:closes|ends|until|->|→)\s*(?:at |on )?` +
		`(\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:\d{2})?)?)[\s.]*$`)
	// waitWordRe is what makes a Progress entry a wait and not a report.
	waitWordRe = regexp.MustCompile(`(?i)\b(?:waiting (?:for|on)|parked|later \(on)\b|⏰ Ends:`)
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

// openBoxes returns the text of the open boxes under the matching headings.
func openBoxes(body string, heading *regexp.Regexp) []string {
	var boxes []string
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if topHeadingRe.MatchString(line) {
			inside = heading.MatchString(line)
			continue
		}
		if match := boxRe.FindStringSubmatch(line); inside && match != nil &&
			(match[1] == " " || match[1] == "/") {
			boxes = append(boxes, strings.TrimSpace(line[strings.Index(line, "]")+1:]))
		}
	}
	return boxes
}

// bare is a wait text without its emphasis and watcher note. A date in front stays:
// only a Progress entry starts with a stamp.
func bare(text string) string {
	return strings.TrimSpace(watcherRe.ReplaceAllString(strings.ReplaceAll(oneLine(text), "**", ""), ""))
}

// boundTo returns the end of the window a text consists of, when it is still ahead.
//
// ⚠️ Together with onlyReferences this is the whole grammar of waits a script may
// decide, in either direction. Do not widen it to read prose: every heuristic that
// did verified a wait on a person or restarted one that still held. A reader is
// cheap, a wrong verdict is not.
func boundTo(ctx context.Context, text string, now time.Time) (time.Time, bool) {
	match := boundRe.FindStringSubmatch(bare(text))
	if match == nil {
		return time.Time{}, false
	}
	at, ok, err := pkg.ParseDeferDate(ctx, match[1])
	return at, err == nil && ok && at.After(now)
}
