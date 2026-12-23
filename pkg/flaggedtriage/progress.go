// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// headingRe accepts every heading level: the vault is not uniform.
var headingRe = regexp.MustCompile(`^(#{1,6})[ \t]+(.*?)\s*$`)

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

// progressSection is a page's Progress section. Reader and writer share it, so an
// entry lands where it is read back.
type progressSection struct {
	// level is the heading's depth, 0 when the page has no such section.
	level   int
	entries []entry
	// first is the byte offset of the first entry; last is the end of the last line
	// that is not blank.
	first, last int
}

func progressEntries(body string) []entry { return scanProgress(body).entries }

// scanProgress reads the section's bullets in page order, each with its continuation
// lines. The section ends at the next heading of its own level or above; a heading
// below it that is a date stamps the bullets under it. Code fences hold neither.
func scanProgress(text string) progressSection {
	var section progressSection
	lines := strings.SplitAfter(text, "\n")
	fenced := fencedLines(lines)
	offset, day, open := 0, "", false
	for i, line := range lines {
		start := offset
		offset += len(line)
		if match := headingRe.FindStringSubmatch(line); match != nil && !fenced[i] {
			depth := len(match[1])
			if section.level == 0 {
				if match[2] == "Progress" {
					section.level, section.last = depth, offset
				}
				continue
			}
			if depth <= section.level {
				return section
			}
			day, open = stampRe.FindStringSubmatch(match[2])[1], false
		}
		if section.level == 0 {
			continue
		}
		if strings.TrimSpace(line) != "" {
			section.last = offset
		}
		switch {
		case !fenced[i] && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")):
			if len(section.entries) == 0 {
				section.first = start
			}
			section.entries = append(section.entries, newEntry(line, day))
			open = true
		case open:
			section.entries[len(section.entries)-1].text += line
		}
	}
	return section
}

// fencedLines marks the lines of code fences, delimiters included. A fence that never
// closes is none: it would hide the rest of the page, and with it the section.
func fencedLines(lines []string) []bool {
	fenced := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		char, length, ok := sweepgate.FenceRun(lines[i])
		if !ok || strings.Contains(strings.TrimLeft(strings.TrimSpace(lines[i]), string(char)), "`") {
			continue
		}
		end := slices.IndexFunc(lines[i+1:], func(line string) bool {
			c, n, ok := sweepgate.FenceRun(line)
			return ok && c == char && n >= length && strings.Trim(line, string(char)+" \t\r\n") == ""
		})
		if end < 0 {
			continue
		}
		for ; end >= 0; end-- {
			fenced[i], fenced[i+1] = true, true
			i++
		}
	}
	return fenced
}

// prepends reports whether the page certainly adds its entries at the top.
func prepends(entries []entry) bool {
	return len(entries) > 1 && entries[0].after(entries[len(entries)-1])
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
