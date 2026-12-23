// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// waitText is the prose that says what a row waits on.
type waitText struct {
	// Clause is the wait itself; Full is the whole entry it was cut from, equal to
	// Clause when the source is a single field.
	Clause string
	Full   string
	// Tail is everything the entry says from the wait on, "" for a single field.
	Tail string
	// Source names where it was read, for the evidence.
	Source string
	// Newest says no later Progress entry follows it.
	Newest bool
	// Cut says the producer truncated the text, so a missing word proves nothing
	// and it never binds the wait to a date.
	Cut bool
	// Day is the date of the Progress entry, inherited from the entry before it when
	// it carries none ("- 06:28 local: …" under a dated one).
	Day string
}

// shown is the text a reader sees: all of a cut text, which probes only in part.
func (w waitText) shown() string {
	if w.Cut {
		return w.Full
	}
	return w.Clause
}

// wording is all the text says from the wait on, less the date somebody looks again.
// A cut text always keeps a word that is no reference.
func (w waitText) wording() string {
	text := w.Clause
	if w.Tail != "" {
		text = w.Tail
	}
	if w.Cut {
		text += " (cut)"
	}
	return recheckRe.ReplaceAllString(text, " ")
}

// parkEntrySource marks a wait read from the Progress section.
const parkEntrySource = "newest park entry"

// noWaitText is what a brief says when the page names no wait that is still current.
const noWaitText = "no current wait text"

var (
	progressHeadingRe = regexp.MustCompile(`^#{1,2} Progress\s*$`)
	headingRe         = regexp.MustCompile(`^#{1,2} `)
	gatingHeadingRe   = regexp.MustCompile(`^# (Success Criteria|Definition of Done|Completion Gate)\s*$`)
	tasksHeadingRe    = regexp.MustCompile(`^# Tasks\s*$`)
	topHeadingRe      = regexp.MustCompile(`^# `)
	boxRe             = regexp.MustCompile(`^\s*-\s*\[([ /xX])\]`)
	dayRe             = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

	// parkMarkers find where an entry starts talking about its wait, most specific
	// first. A bare "park" is not one: "park-gone" and "Parked Prototype Runs" are
	// names, and reading them as a wait probed cards the entry only reported on.
	parkMarkers = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\blater \(on\b`),
		regexp.MustCompile(`⏰ (?:Ends|Next):`),
		regexp.MustCompile(`(?i)\bclock-bound\b`),
		regexp.MustCompile(`(?i)\bwaiting (?:for|on)\b`),
		regexp.MustCompile(`(?i)\bparked(?:\s+(?:until|till|via|on|for|to|pending|with)\b|[*_]*[:.])`),
	}
	sentenceEndRe = regexp.MustCompile(`[.!?][*_)]*\s+[*_(\[]*[A-Z]`)

	instantRe = regexp.MustCompile(
		`\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?`)
	// recheckRe is a date that only restates when somebody looks again. It says
	// nothing about what the row waits on, so it never binds a wait to a date.
	recheckRe = regexp.MustCompile("(?i)(?:defer(?:red)?(?:_date)?|re-?check(?:_at)?|later \\(on|" +
		"park(?:ed)?(?: via)?(?: until| to)?)[\\s:`*=\"'(]*(?:(?:until|to|at|on)\\s+)?" + instantRe.String())
	clockRe    = regexp.MustCompile(`(now\s+)?\b([01]?\d|2[0-3]):([0-5]\d)\b`)
	durationRe = regexp.MustCompile(`(?i)\b\d+\s*-?\s*(?:h|hours?|d|days?|min|minutes?)\b`)
	// windowRe is a measuring window with an end.
	windowRe = regexp.MustCompile(
		`(?is)\b(?:window|soak|observation)\b.*?(?:\bclos(?:es|ing|e)\b|\bends?\b|\buntil\b|->|→)`)
	clockBoundRe = regexp.MustCompile(`(?i)\bclock-bound\b`)
	// scheduleRe is a step the row takes itself at a set time.
	scheduleRe = regexp.MustCompile(`(?i)\b(?:hourly|nightly|daily|weekly|monthly|next|round|run|readings?|re-?read)\b`)
	// eventRe is an outside event: a date beside one is a hope, not the wait.
	eventRe = regexp.MustCompile(`(?i)\b(?:answers?|repl(?:y|ies)|respon[ds]\w*|reviews?|verdict|` +
		`approv\w*|hands?|operator|maintainers?|merge[ds]?|releases?d?|deploy(?:ed|s)?|install(?:ed|s)?|` +
		`decision|decides?)\b`)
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

// newestParkEntry returns the newest Progress entry that names a wait. A wake
// entry ends the search: every wait before it was declared over.
func newestParkEntry(body string) (waitText, bool) {
	entries := progressEntries(body)
	for i := len(entries) - 1; i >= 0; i-- {
		if strings.Contains(entries[i], wakeMarker) {
			break
		}
		for _, marker := range parkMarkers {
			at := marker.FindStringIndex(entries[i])
			if at == nil {
				continue
			}
			clause := entries[i][at[0]:]
			if end := sentenceEndRe.FindStringIndex(clause); end != nil {
				clause = clause[:end[0]+1]
			}
			return waitText{
				Clause: oneLine(clause),
				Tail:   oneLine(entries[i][at[0]:]),
				Full:   entries[i],
				Source: parkEntrySource,
				Newest: i == len(entries)-1,
				Day:    inheritedDay(entries[:i+1]),
			}, true
		}
	}
	return waitText{}, false
}

// inheritedDay is the date of the last entry that carries one.
func inheritedDay(entries []string) string {
	for i := len(entries) - 1; i >= 0; i-- {
		if day := dayOf(entries[i]); day != "" {
			return day
		}
	}
	return ""
}

// staleEntry reports whether every date an entry carries, its stamp included,
// is over: it describes an earlier park than the one a future defer_date sets.
//
// Dates compare by day, so an entry written today is current although its stamp
// has passed. The exception is a re-check instant: once that moment is gone, the
// park it belongs to is too.
func staleEntry(ctx context.Context, text waitText, now time.Time) bool {
	entry := text.Day + " " + text.Full
	dates := instantRe.FindAllString(entry, -1)
	if len(dates) == 0 {
		return false
	}
	today := now.Local().Format(time.DateOnly)
	current := false
	for _, raw := range dates {
		at, ok, err := pkg.ParseDeferDate(ctx, raw)
		if err != nil || !ok {
			continue
		}
		if at.After(now) {
			return false
		}
		if at.Local().Format(time.DateOnly) == today {
			current = true
		}
	}
	return !current || recheckRe.MatchString(entry)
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

// progressEntries splits the Progress section into its top-level bullets, each
// with its continuation lines, oldest first.
func progressEntries(body string) []string {
	var entries []string
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if headingRe.MatchString(line) {
			inside = progressHeadingRe.MatchString(line)
			continue
		}
		switch {
		case !inside:
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "):
			entries = append(entries, line)
		case len(entries) > 0:
			entries[len(entries)-1] += "\n" + line
		}
	}
	if newestFirst(entries) {
		slices.Reverse(entries)
	}
	return entries
}

// newestFirst reports whether a page prepends its entries.
//
// Pages append at either end, so the direction is read from the entries' own
// dates: the first dated entry is newest only when it is later than the last one.
func newestFirst(entries []string) bool {
	var days []string
	for _, entry := range entries {
		if day := dayOf(entry); day != "" {
			days = append(days, day)
		}
	}
	return len(days) > 0 && days[0] > days[len(days)-1]
}

// dayOf is the date an entry is stamped with, "" when it carries none up front.
func dayOf(entry string) string {
	return dayRe.FindString(clip(entry, 40))
}

// dateBound reports whether the wait itself ends at a time, and says which.
//
// live allows a bare clock time: only a live session's own closer is recent
// enough for `12:10` to mean today.
func dateBound(ctx context.Context, text string, now time.Time, live bool) (string, bool) {
	text = recheckRe.ReplaceAllString(text, " ")
	window := windowRe.MatchString(text)
	bound := window || clockBoundRe.MatchString(text)
	if !bound && (eventRe.MatchString(text) || !scheduleRe.MatchString(text)) {
		// Any other prose beside a date may name a person or an event.
		return "", false
	}
	var next time.Time
	dates := instantRe.FindAllString(text, -1)
	for _, raw := range dates {
		at, ok, err := pkg.ParseDeferDate(ctx, raw)
		if err != nil || !ok {
			return "", false
		}
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	if live && len(dates) == 0 {
		next = nextClock(text, now)
	}
	if !next.IsZero() {
		return "the wait is bound to " + next.Format(time.RFC3339), true
	}
	if len(dates) > 0 {
		return "", false
	}
	if clockBoundRe.MatchString(text) {
		return "the wait is declared clock-bound", true
	}
	if window && durationRe.MatchString(text) {
		return "the wait is a time window", true
	}
	return "", false
}

// nextClock is the earliest `hh:mm` still ahead today, skipping `now hh:mm`; zero
// when the text names none.
func nextClock(text string, now time.Time) time.Time {
	var next time.Time
	for _, match := range clockRe.FindAllStringSubmatch(text, -1) {
		if match[1] != "" {
			continue
		}
		hour, _ := strconv.Atoi(match[2])
		minute, _ := strconv.Atoi(match[3])
		at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next
}
