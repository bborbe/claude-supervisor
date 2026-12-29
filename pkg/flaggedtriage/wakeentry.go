// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"strings"
)

const wakeMarker = "fleet-triage: restarting, the wait is over"

// wakeEntryText is the wake's log entry text. It is written to the task's log
// file through `vault-cli log append`, which dates the entry itself — never into
// the page's `# Progress` section.
func wakeEntryText(reason, deferDate, parkEvent string) string {
	entry := wakeMarker + ". " + strings.TrimRight(neutral(reason), ". ") + "."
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

// neutral makes foreign text safe inside one line: no line break, no leading block marker, and no comment opener that would hide the rest of the page.
func neutral(text string) string {
	text = strings.TrimLeft(oneLine(text), "#>*+-=|~ ")
	return strings.NewReplacer("<!--", "<! --", "%%", "% %").Replace(text)
}
