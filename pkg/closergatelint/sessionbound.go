// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closergatelint carries the session-bound classifier the `Stop` hook's
// closer lint applies to a `⏰ Ends:` line.
//
// The rule: a closer may wait on an in-session mechanism (a sub-agent, a Monitor, a
// `run_in_background` shell, a `ScheduleWakeup`, a `CronCreate`) only when the line
// ALSO names something a keeper can read after the session is gone. The classifier
// answers which session-bound class a line waits on, or that it waits on none.
//
// ⚠️ This is a port of `session_bound_class()` in `scripts/closer-gate-lint.py`,
// which stays: the hook is the live caller. The port exists because
// `closer-daily-reading` re-derives every historical record's class through this
// function — a detector fix must reach records already on disk — and that reader is
// now Go. `scripts/tests/testdata/closer-gate-lint-session-bound/` pins the two
// implementations to the same answer over every committed lint fixture.
//
// ⚠️ The distinction the classifier makes is PRODUCER vs WATCHER, and it is "which
// words appear where", not "which words appear":
//
//   - WATCHER — a Monitor, or a clause that labels itself `mechanism:` / `observed
//     by` / `watched by` / `via`. None of these produces the awaited thing; they
//     report on it or wake the session to look. Stripped before classification.
//   - PRODUCER — a sub-agent, a background agent, a `run_in_background` shell, a
//     `CronCreate`, or a BARE `(ScheduleWakeup …)` slot. The awaited thing IS that
//     mechanism's output, so it dies with the session and stays session-bound.
package closergatelint

import (
	"regexp"
	"strings"
)

// EndsMarker is the closer slot the classifier reads.
const EndsMarker = "⏰ Ends:"

// sessionBoundClasses are the five classes, in the order the Python tuple checks
// them. `Monitor` is case-sensitive and must stand alone: a lowercase `monitor`
// inside a path is a file, the opposite of what this class names.
//
// ⚠️ Go's regexp has no lookbehind, so `(?<![\w/.-])Monitor(?![\w/.-])` is spelled
// as a consuming boundary. That is equivalent for a boolean "does it match
// anywhere" test, which is all this package asks.
var sessionBoundClasses = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"background-sub-agent", regexp.MustCompile(
		`(?i)\b(?:background\s+(?:sub-?)?agents?|sub-?agents?|agent\s+tasks?)\b`)},
	{"monitor", regexp.MustCompile(
		`(?:^|[^\p{L}\p{N}_/.-])Monitor(?:$|[^\p{L}\p{N}_/.-])`)},
	{"run-in-background-shell", regexp.MustCompile(
		`(?i)\brun_in_background\b|\bbackground\s+(?:bash|shell)s?\b`)},
	{"schedule-wakeup", regexp.MustCompile(`(?i)\bScheduleWakeup\b`)},
	{"cron-create", regexp.MustCompile(`(?i)\bCronCreate\b`)},
}

// durableClasses are the observables a keeper can read after the session is gone,
// checked BEFORE the session-bound classes: a durable observable anywhere clears the
// closer. A watcher's own timeout is not a clock observable — only a `defer_date`, an
// ISO date or an ISO datetime is.
//
// ⚠️ The clock arm's `(?!\w)` becomes a consuming `(?:[^\w]|$)` because Go has no
// lookahead. The arm is prefix-bounded by design (a `2026-11-09T15` prefix clears),
// so consuming one following character changes nothing a caller can observe.
//
// ⚠️ Python's `\w` is Unicode-aware and Go's is ASCII-only, so every `\w` in the
// Python patterns is spelled `[\p{L}\p{N}_]` here. A narrower class would strip a
// non-ASCII letter out of the awaited body and flip a red closer to clean.
var durableClasses = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"file", regexp.MustCompile(
		`(?i)(?:^|[\s` + "`" + `("'])(?:~|\.{0,2})/[\p{L}\p{N}_.-]+` +
			`|\b[\p{L}\p{N}_-]+\.(?:md|jsonl?|log|ya?ml|txt|out|csv)\b` +
			`|\b(?:files?|mtime)\b`)},
	{"card-id", regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)},
	{"liveness-probe", regexp.MustCompile(
		`(?i)\b(?:session-liveness|liveness-oracle)\.py\b[^\n]*?` +
			`\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b`)},
	{"task-field-read", regexp.MustCompile(
		`(?i)\bvault-cli\b[^\n]*?\btask\s+get\b[^\n]*?["'][^"']+["']\s+` +
			`(?:phase|status|assignee|claude_session_id|task_identifier|defer_date` +
			`|due_date|priority|category|mode|role|flag|title)\b`)},
	{"clock", regexp.MustCompile(
		`\bdefer_date\b|\b\d{4}-\d{2}-\d{2}` +
			`(?:[Tt ]\d{2}(?::\d{2}(?::\d{2}(?:\.\d+)?)?)?(?:[Zz]|[+-]\d{2}:?\d{2})?)?` +
			`(?:[^\p{L}\p{N}_]|$)`)},
	{"external-probe", regexp.MustCompile(
		`(?i)\bPR\b|#\d+\b|\bCI\b|\bgh\s|\bkubectl[\p{L}\p{N}_]*\b|https?://` +
			`|\bpods?\b|\bcontainer\b|\brelease\b|\btag\s+v\d|\bworkflow\b` +
			`|\bdeploy(?:ment)?\b`)},
}

// producer names the mechanisms whose OUTPUT is the awaited thing.
var producer = regexp.MustCompile(
	`(?i)\b(?:background\s+(?:sub-?)?agents?|sub-?agents?|agent\s+tasks?` +
		`|run_in_background|background\s+(?:bash|shell)s?` +
		`|CronCreate)\b`)

// watcherMark is what makes a parenthetical a watcher slot: a Monitor, or the
// `mechanism:` label. A bare `(ScheduleWakeup …)` is a producer, which is what keeps
// `next fleet round 18:26 (ScheduleWakeup, 900 s)` red.
var watcherMark = regexp.MustCompile(`(?i)\bMonitor\b|\bmechanism\s*:`)

// watcherPhrase is the clause form, anchored to the clause END: text after the
// phrase is the session's own follow-up, never the observable.
var watcherPhrase = regexp.MustCompile(
	`(?is)(?:[,;—–-]|\s)*(?:observed|watched|polled)\s+by\b.*$` +
		`|(?:[,;—–-]|\s)*\bvia\s+(?:an?\s+)?(?:Monitor|ScheduleWakeup|CronCreate` +
		`|run_in_background)\b.*$`)

// awaitedFiller is what a slot may hold and still name nothing. A slot left holding
// only filler is not an observable — `⏰ Ends: nothing (Monitor x)` waits on the
// Monitor itself, so it must fall back to the full body and stay red.
var awaitedFiller = regexp.MustCompile(`(?i)\bnothing\b|[^\p{L}\p{N}_]`)

// EndsBody is everything after `⏰ Ends:`, entities and backticks stripped.
func EndsBody(line string) string {
	body := line
	if index := strings.Index(line, EndsMarker); index >= 0 {
		body = line[index+len(EndsMarker):]
	}
	body = strings.ReplaceAll(body, "&nbsp;", " ")
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(body), "`"))
}

// AwaitedBody is `body` with the in-session watcher slots removed — the observable
// it waits on.
func AwaitedBody(body string) string {
	kept := make([]byte, 0, len(body))
	for index := 0; index < len(body); {
		if body[index] == '(' {
			closeIndex := strings.IndexByte(body[index:], ')')
			if closeIndex >= 0 {
				closeIndex += index
				slot := body[index : closeIndex+1]
				// ⚠️ An unbalanced slot is left in place: a truncated record must not
				// have its observable cut away, which is the fail-open direction.
				if watcherMark.MatchString(slot) && !producer.MatchString(slot) {
					index = closeIndex + 1
					continue
				}
			}
		}
		kept = append(kept, body[index])
		index++
	}
	return strings.Trim(watcherPhrase.ReplaceAllString(string(kept), ""), " -—–,;\t")
}

// SessionBoundClass returns the session-bound class a `⏰ Ends:` line waits on with
// no durable observable, or "" when the line waits on nothing session-bound.
//
// `line` may be the whole closer line (the `⏰ Ends:` marker is split off) or the
// body alone.
func SessionBoundClass(line string) string {
	body := EndsBody(line)
	if body == "" {
		return ""
	}
	// ⚠️ Strip the watcher slot BEFORE the durable check: a durable observable
	// anywhere still clears the closer, and removing the slot first keeps a watcher's
	// own id (`Monitor b6yrejohe`) from being read as part of the observable.
	awaited := AwaitedBody(body)
	if awaitedFiller.ReplaceAllString(awaited, "") == "" {
		awaited = body
	}
	for _, class := range durableClasses {
		if class.pattern.MatchString(awaited) {
			return ""
		}
	}
	for _, class := range sessionBoundClasses {
		if class.pattern.MatchString(awaited) {
			return class.name
		}
	}
	return ""
}
