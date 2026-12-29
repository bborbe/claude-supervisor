// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"regexp"
	"slices"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// headingRe accepts every heading level: the vault is not uniform.
var headingRe = regexp.MustCompile(`^(#{1,6})[ \t]+(.*?)\s*$`)

// dayRe is the date an entry or a heading starts with.
var dayRe = regexp.MustCompile(`^[\s*_\-#]*(\d{4}-\d{2}-\d{2})?`)

// entry is one note of the Progress section and the day it is stamped with, if any.
//
// ⚠️ Entries order a brief and a page's writer, and decide nothing. Their stamps mix
// time zones, ranges and planned dates, and a wait in them is prose: every rule that
// read a verdict out of them restarted a row whose wait still held.
type entry struct {
	text, day string
}

// after reports whether e is stamped with a later day than other.
func (e entry) after(other entry) bool { return other.day != "" && e.day > other.day }

// progressSection is a page's Progress section. Reader and writer share it, so an
// entry lands where it is read back.
type progressSection struct {
	// level is the heading's depth, 0 when the page has no such section.
	level   int
	entries []entry
	// first is the byte offset of the first bullet, 0 when there is none; last is the end of the last line
	// that is not blank.
	first, last int
}

func progressEntries(body string) []entry { return scanProgress(body).entries }

// pageProgressEntries returns the page's Progress entries: the log file's dated
// entries when the page has a log file that holds any, else the page's
// `# Progress` section.
func pageProgressEntries(page pkg.VaultWaitPage) []entry {
	if entries := logEntries(page.Log); len(entries) > 0 {
		return entries
	}
	return progressEntries(page.Body)
}

// datedLogLine matches the first line of a dated log entry.
var datedLogLineRe = regexp.MustCompile(`^(?:- |## )\d{4}-\d{2}-\d{2}`)

// logEntries reads the dated entries of a log file content, with their indented
// continuation lines. The log frontmatter and blank lines are skipped.
func logEntries(logText string) []entry {
	lines := strings.Split(logText, "\n")
	entries := make([]entry, 0)
	for i := 0; i < len(lines); i++ {
		if !datedLogLineRe.MatchString(lines[i]) {
			continue
		}
		text := lines[i]
		for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  ") {
			i++
			text += "\n" + lines[i]
		}
		entries = append(entries, newEntry(text, ""))
	}
	return entries
}

// scanProgress reads the section's notes in page order: bullets, sub-headings and loose
// lines, each with its continuation lines. The section ends at the next heading of its
// own level or above; a sub-heading's date stamps the notes under it. Code fences hold
// neither.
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
			day, open = dayRe.FindStringSubmatch(match[2])[1], false
			section.last = offset
			if match[2] != day {
				section.entries = append(section.entries, newEntry(line, day))
			}
			continue
		}
		if section.level == 0 {
			continue
		}
		if strings.TrimSpace(line) != "" {
			section.last = offset
		}
		switch {
		case !fenced[i] && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")):
			if section.first == 0 {
				section.first = start
			}
			section.entries = append(section.entries, newEntry(line, day))
			open = true
		case open:
			section.entries[len(section.entries)-1].text += line
		case strings.TrimSpace(line) != "":
			section.entries = append(section.entries, newEntry(line, day))
			open = true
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
	if own := dayRe.FindStringSubmatch(line)[1]; own != "" {
		day = own
	}
	return entry{text: line, day: day}
}
