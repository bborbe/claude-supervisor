// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"strings"
	"time"
)

// wakeMarker opens every wake entry.
const wakeMarker = "fleet-triage: restarting, the wait is over"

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

// insertProgress adds entry to the page's Progress section at the end the page
// appends at, and creates the section when there is none. Every other byte stays.
func insertProgress(text, entry string) string {
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	entry += newline
	section := scanProgress(text)
	switch {
	case section.level == 0:
		return terminated(text, newline) + newline + "# Progress" + newline + newline + entry
	case section.first > 0 && prepends(section.entries):
		return text[:section.first] + entry + text[section.first:]
	}
	return terminated(text[:section.last], newline) + entry + text[section.last:]
}

func terminated(text, newline string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + newline
}
