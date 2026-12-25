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
}

// noWaitText is what a brief says when the page names no wait that is still current.
const noWaitText = "no current wait text"

var (
	gatingHeadingRe = regexp.MustCompile(`^# (Success Criteria|Definition of Done|Completion Gate)\s*$`)
	tasksHeadingRe  = regexp.MustCompile(`^# Tasks\s*$`)
	topHeadingRe    = regexp.MustCompile(`^# `)
	boxRe           = regexp.MustCompile(`^\s*-\s*\[([ /xX])\]`)

	// watcherRe is a closer's `(mechanism, id)` note, and nothing longer.
	watcherRe = regexp.MustCompile(`(?i)\s*\((?:watcher|background(?: \w+)?),\s*[\w-]+\)[\s.]*$`)
	// boundRe is the one wait on a time that is understood: a window and its end.
	boundRe = regexp.MustCompile(`(?i)^(?:(?:⏰ Ends:|waiting (?:for|on)|parked(?: until| on)?|the|a)\s+)*` +
		`(?:\d+\s*-?\s*(?:h|hours?|d|days?|min|minutes?)\s+)?(?:(?:soak|observation|measuring)\s+)?` +
		`(?:window|soak|observation)\s*(?:closes|ends|until|->|→)\s*(?:at |on )?` +
		`(\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:\d{2})?)?)[\s.]*$`)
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

// bare is a wait text without its emphasis and watcher note.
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

// The phrases a wait on references may consist of, one reference each.
const (
	leadPhrase = `(?i)^(?:(?:⏰ Ends:|waiting (?:for|on)|parked on|later \(on)\s+)?(?:the |a )?`
	prPhrase   = `(?:(?:https?://)?github\.com/[\w.-]+/[\w.-]+/pull/\d+|[\w.-]+/[\w.-]+#\d+)`
)

var (
	understoodRes = []*regexp.Regexp{
		regexp.MustCompile(leadPhrase + `(?:(?:bot )?(?:re-?)?(?:review|approval|merge)(?: verdict)? (?:of|on|for) (?:the )?)?` +
			`(?:PR |pull request )?` + prPhrase +
			`(?: at head [0-9a-f]{7,40})?(?:(?: to be| is)? (?:merged|reviewed|approved|closed))?\)?$`),
		regexp.MustCompile(leadPhrase + `(?:operator answers? (?:to|on) (?:the )?)?(?:attention )?card [0-9a-f]{32}` +
			`(?:(?: is| to be)? answered)?\)?$`),
		regexp.MustCompile(leadPhrase + `(?:blocker )?\[\[\]\](?:(?: is| to be)? (?:completed|done|finished))?\)?$`),
		regexp.MustCompile(leadPhrase + `release of [\w.-]+/[\w.-]+ (?:with|containing) (?:commit )?[0-9a-f]{7,40}\)?$`),
	}
	// plainLinkRe is a wikilink without an alias, whose words nobody reads.
	plainLinkRe = regexp.MustCompile(`\[\[[^\[\]|]+\]\]`)
	// markdownPRRe is a pull request written as a link to itself.
	markdownPRRe = regexp.MustCompile(`\[(` + prPhrase + `)\]\(` + prPhrase + `\)`)
	joinRe       = regexp.MustCompile(`\s*,\s*(?:and\s+)?|\s+and\s+`)
)

// onlyReferences reports whether text consists of known phrases, each about one
// reference that has to end. A word outside them may be the wait itself.
func onlyReferences(text string) bool {
	text = plainLinkRe.ReplaceAllString(strings.ReplaceAll(text, "`", ""), "[[]]")
	text = markdownPRRe.ReplaceAllString(text, "$1")
	for _, part := range joinRe.Split(strings.TrimRight(text, ". "), -1) {
		known := false
		for _, re := range understoodRes {
			known = known || re.MatchString(part)
		}
		if !known {
			return false
		}
	}
	return true
}
