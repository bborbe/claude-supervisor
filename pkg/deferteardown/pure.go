// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package deferteardown is the Go port of `scripts/defer-teardown.py`.
package deferteardown

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// bareTimePattern matches a bare `HH:MM`, one- or two-digit hour.
var bareTimePattern = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

// linkPattern matches a wikilink target.
var linkPattern = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// ResolveTime is `(value, "")` or `("", reason)`. Only a bare `HH:MM` is rewritten.
//
// ⚠️ **A time already past REFUSES rather than rolling to tomorrow.** A defer that quietly moves
// a day is the defect the message names: the operator asked for today, the tool silently booked
// tomorrow, and nothing in the output says so.
func ResolveTime(arg string, now time.Time) (string, string) {
	text := strings.TrimSpace(arg)
	match := bareTimePattern.FindStringSubmatch(text)
	if match == nil {
		return text, ""
	}
	hour, _ := strconv.Atoi(match[1])
	minute, _ := strconv.Atoi(match[2])
	instant := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !instant.After(now) {
		return "", text + " today (" + instant.Format("2006-01-02T15:04:05-07:00") + ") has already passed — " +
			"never rolled to tomorrow silently; pass a date or an ISO instant"
	}
	return instant.Format("2006-01-02T15:04:05-07:00"), ""
}

// SectionLinks is the wikilinks under `heading` up to the next heading of the same or a higher
// level.
//
// ⚠️ **The heading is matched by PREFIX, exactly as the defer step's `awk '/^# Tasks/'` matches
// it.** An exact match would read `# Tasks (open)` as no section at all, so the teardown would
// see zero workers on a tree the defer step had just walked — an under-close with no error.
func SectionLinks(body, heading string) []string {
	level := len(strings.SplitN(heading, " ", 2)[0])
	endPattern := regexp.MustCompile(`^#{1,` + strconv.Itoa(level) + `} `)
	var out []string
	on := false
	for _, line := range strings.Split(body, "\n") {
		if !on {
			if strings.HasPrefix(line, heading) {
				on = true
			}
			continue
		}
		if endPattern.MatchString(line) {
			break
		}
		for _, match := range linkPattern.FindAllStringSubmatch(line, -1) {
			out = append(out, strings.TrimSpace(match[1]))
		}
	}
	return out
}

// LivenessWord reads `liveness-oracle.py --check`'s verdict.
//
// ⚠️ **Only `LIVE` goes to stdout; `ABSENT`, `AMBIGUOUS` and `UNKNOWN` go to STDERR.** Reading
// stdout alone turns every dead session into `unknown` and blocks the whole tree — a silent
// no-teardown that looks like caution. The fallback to stderr is the whole point of this
// function.
//
// The second return is whether the answer is *known*: `LIVE` and `ABSENT` are verdicts, anything
// else is "could not tell", which the caller must not treat as alive or dead.
func LivenessWord(stdout, stderr string) (live, known bool) {
	text := strings.TrimSpace(stdout)
	if text == "" {
		text = strings.TrimSpace(stderr)
	}
	word := ""
	if fields := strings.Fields(text); len(fields) > 0 {
		word = fields[0]
	}
	switch word {
	case "LIVE":
		return true, true
	case "ABSENT":
		return false, true
	default:
		return false, false
	}
}
