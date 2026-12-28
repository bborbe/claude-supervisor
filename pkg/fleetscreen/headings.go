// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen

import (
	"regexp"
	"strings"
)

// CanonicalHeadings are the ten exact `## <name>` section headings the render must carry,
// once each (SC1 render-structure, SC3 exact-heading). The roster is not one of them: the
// marker line and the roster table sit before the first `## ` heading.
var CanonicalHeadings = []string{
	"## Next focus",
	"## Classification (non-progressing)",
	"## 📋 Open with the operator",
	"## Needs-input",
	"## Escalation report",
	"## Drive leg",
	"## Read-only context sent this sweep",
	"## Course-correction drafts awaiting approval",
	"## Snapshot written",
	"## The round's debt",
}

// canonicalHeadingLines maps a matched section key to its canonical heading line.
var canonicalHeadingLines = map[string]string{
	"next focus":                        "## Next focus",
	"classification":                    "## Classification (non-progressing)",
	"open with the operator":            "## 📋 Open with the operator",
	"needs-input":                       "## Needs-input",
	"escalation report":                 "## Escalation report",
	"drive leg":                         "## Drive leg",
	"read-only context sent this sweep": "## Read-only context sent this sweep",
	"course-correction drafts awaiting approval": "## Course-correction drafts awaiting approval",
	"snapshot written":                           "## Snapshot written",
	"the round's debt":                           "## The round's debt",
}

var (
	headingNumberRe   = regexp.MustCompile(`^\d+\.\s*`)
	headingTrailingRe = regexp.MustCompile(`\s*\([^()]*\)\s*$`)
)

// sectionHeading is one recognized section heading line from the delegate's render.
type sectionHeading struct {
	key   string // matched section key, "" when the line is not a known section heading
	title string // heading text with the heading markers and leading number stripped
	rest  string // inline content written after ": " on the heading line, if any
}

// headingKey reduces a section heading's text to a stable key, tolerant of numbering, the
// 📋 emoji and a trailing parenthetical ("(non-progressing rows)", "(routed to manager row
// 11)"), and returns "" when the text names none of the known sections.
func headingKey(text string) string {
	t := strings.TrimSpace(headingNumberRe.ReplaceAllString(strings.TrimSpace(text), ""))
	t = strings.TrimSpace(strings.TrimPrefix(t, "📋"))
	for {
		next := headingTrailingRe.ReplaceAllString(t, "")
		if next == t {
			break
		}
		t = strings.TrimSpace(next)
	}
	lower := strings.ToLower(strings.Join(strings.Fields(t), " "))
	switch {
	case lower == "roster":
		return "roster"
	case lower == "next focus":
		return "next focus"
	case strings.HasPrefix(lower, "classification"):
		return "classification"
	case strings.Contains(lower, "open with the operator"):
		return "open with the operator"
	case strings.HasPrefix(lower, "needs-input"):
		return "needs-input"
	case strings.HasPrefix(lower, "escalation report"):
		return "escalation report"
	case strings.HasPrefix(lower, "drive leg"):
		return "drive leg"
	case strings.HasPrefix(lower, "read-only context sent this sweep"):
		return "read-only context sent this sweep"
	case strings.HasPrefix(lower, "course-correction drafts awaiting approval"):
		return "course-correction drafts awaiting approval"
	case strings.HasPrefix(lower, "snapshot written"):
		return "snapshot written"
	case strings.Contains(lower, "round's debt") || strings.Contains(lower, "round debt"):
		return "the round's debt"
	}
	return ""
}

// parseSectionHeading recognizes a delegate-written section heading — `== Title ==`,
// `## Title`, or a numbered `N. Title` line at column 0 — and returns its key, title text
// and any inline content after ": ".
func parseSectionHeading(line string) (sectionHeading, bool) {
	trimmed := strings.TrimRight(line, " \t\r")
	if trimmed == "" {
		return sectionHeading{}, false
	}
	inner := ""
	switch {
	case strings.HasPrefix(trimmed, "== ") && strings.HasSuffix(trimmed, " ==") && len(trimmed) > 6:
		inner = strings.TrimSpace(trimmed[3 : len(trimmed)-3])
	case strings.HasPrefix(trimmed, "## "):
		inner = strings.TrimSpace(trimmed[3:])
	case isRawNumberedHeading(trimmed):
		i := strings.Index(trimmed, ". ")
		if i < 0 {
			return sectionHeading{}, false
		}
		inner = strings.TrimSpace(trimmed[i+2:])
	default:
		return sectionHeading{}, false
	}
	head, rest, hasRest := strings.Cut(inner, ": ")
	key := headingKey(head)
	if key == "" {
		return sectionHeading{}, false
	}
	title := strings.TrimSpace(headingNumberRe.ReplaceAllString(strings.TrimSpace(head), ""))
	if hasRest {
		return sectionHeading{key: key, title: title, rest: strings.TrimSpace(rest)}, true
	}
	return sectionHeading{key: key, title: title}, true
}

// NormalizeHeadings rewrites the delegate's section headings to the ten canonical `## <name>`
// headings and drops the Roster heading, so the marker line and the roster table sit before
// the first `## ` heading. Every other line is left untouched and the rewrite is idempotent.
// Inline content written on a heading line ("Round debt: none") is kept on the line under
// the canonical heading so no token line is lost.
func NormalizeHeadings(render string) string {
	lines := strings.Split(render, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		h, ok := parseSectionHeading(line)
		if !ok {
			out = append(out, line)
			continue
		}
		if h.key == "roster" {
			continue
		}
		canonical, known := canonicalHeadingLines[h.key]
		if !known {
			out = append(out, line)
			continue
		}
		out = append(out, canonical)
		if h.rest != "" {
			out = append(out, h.title+": "+h.rest)
		}
	}
	return strings.Join(out, "\n")
}

// MissingCanonicalHeadings returns the canonical headings that do not occur exactly once as
// a line in render.
func MissingCanonicalHeadings(render string) []string {
	counts := map[string]int{}
	for _, line := range strings.Split(render, "\n") {
		counts[strings.TrimRight(line, " \t\r")]++
	}
	missing := []string{}
	for _, heading := range CanonicalHeadings {
		if counts[heading] != 1 {
			missing = append(missing, heading)
		}
	}
	return missing
}

// FirstLineIsMarker reports whether the render's first non-empty line is the round's marker
// line ("fleet round <round> …", any case).
func FirstLineIsMarker(render string) bool {
	for _, line := range strings.Split(render, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		return strings.HasPrefix(strings.ToLower(t), "fleet round ")
	}
	return false
}

// RosterBeforeFirstHeading reports whether a roster table (a box-table top border line)
// appears before the first `## ` heading.
func RosterBeforeFirstHeading(render string) bool {
	for _, line := range strings.Split(render, "\n") {
		if strings.HasPrefix(line, "## ") {
			return false
		}
		if strings.HasPrefix(strings.TrimSpace(line), "┌") {
			return true
		}
	}
	return false
}
