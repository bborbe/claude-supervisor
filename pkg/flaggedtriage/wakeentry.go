// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"regexp"
	"strings"
	"time"
)

// wakeMarker opens every wake entry. newestParkEntry reads it back.
const wakeMarker = "fleet-triage: restarting, the wait is over"

var (
	// anyProgressRe accepts every heading level: the vault is not uniform.
	anyProgressRe = regexp.MustCompile(`^(#{1,6})[ \t]+Progress\s*$`)
	anyHeadingRe  = regexp.MustCompile(`^(#{1,6})[ \t]+\S`)
	fenceRe       = regexp.MustCompile("^\\s*(?:```|~~~)")
)

// wakeEntry is the one-line record of a wake.
func wakeEntry(now time.Time, reason, deferDate, parkEvent string) string {
	entry := "- " + now.Local().Format("2006-01-02 15:04") + " — " + wakeMarker + ". " +
		strings.TrimRight(neutral(reason), ". ") + "."
	deferDate, parkEvent = neutral(deferDate), strings.TrimRight(neutral(parkEvent), ". ")
	switch {
	case deferDate != "" && parkEvent != "":
		entry += " Was parked until " + deferDate + " on: " + parkEvent + "."
	case deferDate != "":
		entry += " Was parked until " + deferDate + "."
	case parkEvent != "":
		entry += " Was parked on: " + parkEvent + "."
	}
	return entry
}

// neutral makes foreign text safe inside one line: no line break, no leading block
// marker, and no comment opener that would hide the rest of the page.
func neutral(text string) string {
	text = strings.TrimLeft(oneLine(text), "#>*+-=|~ ")
	return strings.NewReplacer("<!--", "<! --", "%%", "% %").Replace(text)
}

// progressSection is where a page's Progress section lies, as byte offsets.
type progressSection struct {
	level   int
	bullets []string
	// first is the start of the first entry; last is the end of the last line that
	// is not blank.
	first, last int
}

// insertProgress adds entry to the page's Progress section at the end the page
// appends at, and creates the section when there is none. Every other byte stays.
func insertProgress(text, entry string) string {
	section := findProgress(text)
	switch {
	case section.level == 0:
		return withNewline(text) + "\n# Progress\n\n" + entry + "\n"
	case newestFirst(section.bullets):
		return text[:section.first] + entry + "\n" + text[section.first:]
	}
	return withNewline(text[:section.last]) + entry + "\n" + text[section.last:]
}

// findProgress scans the page, reading no heading or entry inside a code fence.
func findProgress(text string) progressSection {
	var section progressSection
	offset := 0
	fenced := false
	for _, line := range strings.SplitAfter(text, "\n") {
		start := offset
		offset += len(line)
		if fenceRe.MatchString(line) {
			fenced = !fenced
		}
		heading := 0
		if match := anyHeadingRe.FindStringSubmatch(line); match != nil && !fenced {
			heading = len(match[1])
		}
		if section.level == 0 {
			if heading > 0 && anyProgressRe.MatchString(line) {
				section.level, section.last = heading, offset
			}
			continue
		}
		if heading > 0 && heading <= section.level {
			break
		}
		section.add(line, start, fenced)
	}
	return section
}

func (s *progressSection) add(line string, start int, fenced bool) {
	if !fenced && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")) {
		if len(s.bullets) == 0 {
			s.first = start
		}
		s.bullets = append(s.bullets, line)
	}
	if strings.TrimSpace(line) != "" {
		s.last = start + len(line)
	}
}

func withNewline(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}
