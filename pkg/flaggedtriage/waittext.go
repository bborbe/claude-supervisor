// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"regexp"
	"slices"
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
	headingRe       = regexp.MustCompile(`^(#{1,6}) +(.*?)\s*$`)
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

// entry is one bullet of the Progress section and the span its stamp covers: a
// moment, a whole day, or everything when it carries no date.
type entry struct {
	text     string
	stamped  bool
	from, to time.Time
}

// after reports whether e is certainly later than other.
func (e entry) after(other entry) bool {
	return e.stamped && other.stamped && e.from.After(other.to)
}

// progressEntries splits the Progress section into its bullets, in page order, each
// with its continuation lines. The section ends at the next heading of its own level
// or above; a heading below it that is a date stamps the bullets under it.
func progressEntries(body string) []entry {
	var entries []entry
	level, day := 0, ""
	open := false
	for _, line := range strings.Split(body, "\n") {
		if match := headingRe.FindStringSubmatch(line); match != nil {
			switch depth := len(match[1]); {
			case level == 0 && depth <= 2 && match[2] == "Progress":
				level = depth
			case depth <= level:
				level = 0
			}
			day, open = stampRe.FindStringSubmatch(match[2])[1], false
			continue
		}
		switch {
		case level == 0:
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "):
			entries = append(entries, newEntry(line, day))
			open = true
		case open:
			entries[len(entries)-1].text += "\n" + line
		}
	}
	return entries
}

func newEntry(line, day string) entry {
	e := entry{text: line}
	stamp := stampRe.FindStringSubmatch(line)
	if stamp[1] != "" {
		day = stamp[1]
	}
	from, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		return e
	}
	e.stamped, e.from, e.to = true, from, from.AddDate(0, 0, 1).Add(-time.Nanosecond)
	if stamp[2] == "" {
		return e
	}
	layout, value := "2006-01-02 15:04", day+" "+stamp[2]
	if stamp[3] != "" {
		layout, value = layout+"Z07:00", value+stamp[3]
	}
	at, err := time.ParseInLocation(layout, value, time.Local)
	if err != nil {
		return entry{text: line}
	}
	e.from, e.to = at, at.Add(time.Minute-time.Nanosecond)
	return e
}

// newestEntry returns the entry that is certainly later than every other. Pages
// append at either end, so only the stamps say which one that is.
func newestEntry(entries []entry) (entry, bool) {
	for i, candidate := range entries {
		if !slices.ContainsFunc(slices.Delete(slices.Clone(entries), i, i+1),
			func(other entry) bool { return !candidate.after(other) }) {
			return candidate, true
		}
	}
	return entry{}, false
}

// mayStillWait reports whether an entry speaks of a wait that no later entry follows.
func mayStillWait(entries []entry) bool {
	return slices.ContainsFunc(entries, func(e entry) bool {
		return waitWordRe.MatchString(e.text) &&
			!slices.ContainsFunc(entries, func(other entry) bool { return other.after(e) })
	})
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
