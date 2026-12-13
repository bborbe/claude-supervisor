// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package deferteardown is the Go port of `scripts/defer-teardown.py`.
package deferteardown

import (
	"regexp"
	"sort"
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

// CloseOrder is the bottom-up close order: workers first, then their goal manager, then the
// topic manager. Closing a manager before its workers would strand them.
var CloseOrder = map[string]int{"worker": 0, "goal-manager": 1, "topic-manager": 2}

// Row is one node of the tree to tear down.
type Row struct {
	Kind      string
	SessionID string
}

// Plan is the close order over the rows not known to be idle, with the caller excluded.
//
// ⚠️ **A row is skipped only when liveness is KNOWN dead.** A `nil`/absent entry means "could not
// tell", which must not be read as alive — the caller would tear down a running session — nor as
// dead, which would leave it open. It is included, and the close itself decides.
//
// ⚠️ **The caller is never in the plan:** a session closing itself would kill the very process
// driving the teardown.
func Plan(rows []Row, live map[string]bool, caller string) []Row {
	todo := make([]Row, 0, len(rows))
	for _, row := range rows {
		if known, ok := live[row.SessionID]; ok && !known {
			continue
		}
		if row.SessionID == caller {
			continue
		}
		todo = append(todo, row)
	}
	sort.SliceStable(todo, func(i, j int) bool {
		return CloseOrder[todo[i].Kind] < CloseOrder[todo[j].Kind]
	})
	return todo
}

// Frontmatter is the page's top-level frontmatter keys and its body.
//
// ⚠️ **Only top-level keys count.** A line starting with a space, a tab or `-` is nested (a
// list item under a key, or an indented child), and reading it as a key would invent fields the
// page never declared. A page with no frontmatter returns an empty map and the whole text as its
// body — never an error, because a page without frontmatter is a page, not a failure.
func Frontmatter(text string) (map[string]string, string) {
	if !strings.HasPrefix(text, "---\n") {
		return map[string]string{}, text
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return map[string]string{}, text
	}
	end += 4
	fm := map[string]string{}
	for _, line := range strings.Split(text[4:end], "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		fm[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `'"`)
	}
	return fm, text[end+4:]
}

// SubjectDirs are the vault directories each subject kind lives in.
var SubjectDirs = map[string][]string{
	"goal":  {"24 Goals", "23 Goals", "goals"},
	"topic": {"23 Topics", "topics"},
	"task":  {"25 Tasks", "24 Tasks", "tasks"},
}

// FindPage is the page path for a subject, or "" when no directory holds it.
func FindPage(root, kind, name string, isFile func(string) bool) string {
	for _, dir := range SubjectDirs[kind] {
		path := root + "/" + dir + "/" + name + ".md"
		if isFile(path) {
			return path
		}
	}
	return ""
}
