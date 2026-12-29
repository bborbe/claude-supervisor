// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	wikilinkRe       = regexp.MustCompile(`\[\[(.+?)\]\]`)
	progressHeaderRe = regexp.MustCompile(`(?m)^# Progress\s*\n`)
	goalsHeaderRe    = regexp.MustCompile(`(?m)^## Goals\s*\n`)
	checkboxRe       = regexp.MustCompile(`^\s*-\s*\[([ xX/])\]`)
	struckRowRe      = regexp.MustCompile(`^\s*-\s*\[ \]\s*~~\[\[[^\]]+\]\]~~`)
	goalsItemRe      = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
)

// yamlNulls are YAML's null spellings. The scalar readers are raw regexes with
// no YAML decoding, so a bare `null` reaches them as the four-character string
// "null".
var yamlNulls = map[string]bool{"": true, "~": true, "null": true, "Null": true, "NULL": true}

// keyedRe memoises the patterns that are built from a key on every call.
//
// The scalar and block readers and CheckboxCount each compile a pattern out of
// their argument, and a sweep pass calls them once per frontmatter field per
// task file, over every subject. Compiling the same handful of patterns hundreds
// of times a minute measured 13 % of the daemon's CPU in a 10 s profile, so the
// compile is memoised here.
//
// The key vocabulary is the frontmatter field names and section headings — a
// bounded set — so the cache cannot grow without bound.
var (
	keyedReMu sync.RWMutex
	keyedRe   = map[string]*regexp.Regexp{}
)

// compiledCached compiles pattern once and returns the memoised regexp.
func compiledCached(pattern string) *regexp.Regexp {
	keyedReMu.RLock()
	cached, ok := keyedRe[pattern]
	keyedReMu.RUnlock()
	if ok {
		return cached
	}

	keyedReMu.Lock()
	defer keyedReMu.Unlock()
	if cached, ok := keyedRe[pattern]; ok {
		return cached
	}
	compiled := regexp.MustCompile(pattern)
	keyedRe[pattern] = compiled
	return compiled
}

// WikilinkTarget reduces one frontmatter list entry to the name it names.
//
// It is the map-side twin of the old raw-text reader's per-entry handling: a
// caller that reads a page's frontmatter as a YAML map gets `[[Name]]` (or
// `'[[The Fleet”s …]]'`) and must arrive at the same `Name` a raw-text caller
// arrives at. Without it, admission compares `[[Name]]` against `Name`, matches
// nothing, and silently drops every row — the direction that closes sessions.
//
// A bare entry (no brackets) is returned trimmed and apostrophe-unescaped, which
// is what the text reader's scalar-list branches produce.
func WikilinkTarget(entry string) string {
	trimmed := strings.TrimSpace(entry)
	if hit := wikilinkRe.FindStringSubmatch(trimmed); hit != nil {
		return UnescapeApostrophes(strings.TrimSpace(hit[1]))
	}
	return UnescapeApostrophes(strings.Trim(trimmed, `'"`))
}

// UnescapeApostrophes undoes YAML's `”` escape for an apostrophe inside a
// single-quoted scalar.
//
// The vault writes frontmatter lists as `- '[[Name]]'`, and a name carrying an
// apostrophe is stored as `- '[[The Fleet”s Deterministic Python Jobs]]'`. Both
// frontmatter readers — the raw-text reader and goalsOf in package pkg — read the
// wikilink TARGET out of that serialized text, so without this the target comes
// back still doubled and matches no page; "no page" is the direction that
// silently drops a row.
//
// ⚠️ Applied to the FRONTMATTER side of a name comparison, and only that side.
// DeclaredMembers reads markdown (`## Goals`), not YAML, so it never carries the
// escape and is deliberately not unescaped — the same asymmetry
// claude-wrapper manager-predispatch states. A no-op for every name carrying no
// `”`, which is every other name in the vault.
func UnescapeApostrophes(name string) string {
	return strings.ReplaceAll(name, "''", "'")
}

// ProgressHash is sha256 of the `# Progress` section body, hex, first 16 chars.
//
// An empty section or no section hashes the empty string.
func ProgressHash(text string) string {
	body, _ := cutProgressSection(text)
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

// ProgressTail returns the last non-empty line of the page's `# Progress`
// section, or "" when the section is absent or empty.
//
// It is the human-readable half of the stall signal: ProgressHash says the
// section has not moved, and this says what it last said — so an escalation can
// quote the wait instead of only its hash.
//
// The returned line is cloned out of text. A substring of the page body shares
// the body's backing array, so retaining the tail would pin the whole page body
// in the flagged-tick row snapshot — measured 2026-12-15 on v0.499.0 (profile
// 11:52:25, pid 81363): 29.93 MiB of retained task page bodies under the
// snapshot cache's taskFields path, pinned by these tail substrings.
func ProgressTail(text string) string {
	body, ok := cutProgressSection(text)
	if !ok {
		return ""
	}
	lines := strings.Split(body, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return strings.Clone(trimmed)
		}
	}
	return ""
}

// CheckboxCount renders `n/m` ticked-vs-total checkboxes, optionally scoped to a
// `# <section>`.
//
// A section with no boxes, or an absent section, returns `—`. A struck row is
// excluded: its content begins with a struck wikilink and its box is `[ ]`.
func CheckboxCount(text, section string) string {
	body := text
	if section != "" {
		header := compiledCached(`(?m)^# ` + regexp.QuoteMeta(section) + `\s*\n`)
		extracted, ok := cutSection(text, header, []string{"\n# "})
		if !ok {
			return "—"
		}
		body = extracted
	}
	boxes := make([]string, 0)
	for _, line := range strings.Split(body, "\n") {
		hit := checkboxRe.FindStringSubmatch(line)
		if hit == nil || struckRowRe.MatchString(line) {
			continue
		}
		boxes = append(boxes, hit[1])
	}
	if len(boxes) == 0 {
		return "—"
	}
	ticked := 0
	for _, box := range boxes {
		if box == "x" || box == "X" {
			ticked++
		}
	}
	return fmt.Sprintf("%d/%d", ticked, len(boxes))
}

// Task carries the frontmatter-derived fields a task read returns, plus the two
// enrichment inputs the digest reads.
type Task struct {
	// ID is the row's index id, which is how a body and the frontmatter fields
	// the list projection omits are read back. Empty on a fixture row read from
	// disk (the fixture reader has only the filename), and on a caller's
	// hand-built fixture.
	//
	// It is deliberately NOT an input to Digest: Digest hashes what a verdict
	// depends on, and the id is a lookup key, not a fact about the row.
	ID string
	// BodyDerived reports that this row already carries the body-derived fields
	// (ProgressHash, Met) plus the frontmatter-only DeclaredWait, so a caller need
	// not read the page.
	//
	// It is a flag rather than "ProgressHash != \"\"" because an empty hash is a
	// real value and an empty Met would be read as "no checkboxes" where the text
	// path spells "—". Inferring completeness from the values would read an index
	// that serves neither field as one that serves both.
	//
	// Like ID, it is not an input to Digest: it describes how the row was read,
	// not what the row says.
	BodyDerived     bool
	Name            string
	Status          string
	Phase           string
	OperatorFlagged bool
	Role            string
	// Mode is the row's spawn mode, NORMALISED to `interactive` or `headless`.
	//
	// `flagged-rows.py`'s `SPAWN_MODES` admits only those two; a page carrying
	// anything else (`non_interactive` was live on eight pages) is normalised to
	// the fleet default and REPORTED rather than copied through, because the spawn
	// layer accepts two values and a third would be rejected at spawn time.
	Mode         string
	Session      string
	SessionIDs   []string
	Goals        []string
	BlockedBy    []string
	DeferDate    string
	DeclaredWait string
	// ProgressHash is the task's change signal: the `# Progress` section's hash,
	// or — when the task has a log file — the hash of the log's dated entries
	// (LogProgressHash). The task source sets it, so every reader below sees the
	// log-backed value without knowing a log exists.
	ProgressHash string
	Met          string
	// Mtime is the task's change instant: the page's own mtime, or — when the
	// task has a log file — the log file's own mtime. The task source sets it.
	Mtime time.Time
	// Liveness and Stuck are set by a later enrichment pass. They default to
	// "none" and false, which is what the digest uses for a caller that has not
	// enriched them (the fixture calls the digest before enrichment).
	Liveness string
	Stuck    bool
	// Deferred is IsDeferred(now, t) at the tick's instant — the row's
	// defer_date is still ahead. Set by ApplyDeferred in PrepareShared and an
	// input to Digest, so a defer date crossing from future to due flips this
	// bit and moves the digest: that crossing is how a due defer_date wakes the
	// manager now that the gate is the only wake source.
	Deferred bool

	// The render-only flags below are set by the classification pass and are NOT
	// inputs to Digest. Adding one to Digest would silently change what "unchanged"
	// means and break lockstep with the plugin's port.
	InFlight           bool
	ExternalWait       bool
	DeclaredWaitActive bool
	UnregisteredPark   bool
	FeedGate           bool
	BlockedUpstream    bool
	BlockedByUnmet     []string
}

// splitScalarList splits a comma list, trimming quotes from each item.
func splitScalarList(rest string) []string {
	parts := strings.Split(rest, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		out = append(out, UnescapeApostrophes(strings.Trim(trimmed, `'"`)))
	}
	return out
}

// collectGroups returns group 1 of every match, YAML-unescaped.
func collectGroups(matches [][]string) []string {
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, UnescapeApostrophes(match[1]))
	}
	return out
}

// cutProgressSection returns the body of the page's `# Progress` section: the
// text after its heading, up to the next H1 heading.
//
// The boundary is markdown-aware in two ways the generic cutSection is not: a
// `## ` (or deeper) sub-heading stays inside the section, and a `# ` line
// inside a fenced code block is content, not a heading. A Progress section
// built from sub-headings routinely carries fenced shell output whose comment
// lines start with `# `; reading one of those as the section's end freezes the
// hash at that line, so every later append — the documented recovery from a
// stalled row — leaves the stall signal unmoved.
func cutProgressSection(text string) (string, bool) {
	loc := progressHeaderRe.FindStringIndex(text)
	if loc == nil {
		return "", false
	}
	return progressBodyEnd(text[loc[1]:]), true
}

// progressBodyEnd trims a section body at the first H1 heading outside a fenced
// code block.
func progressBodyEnd(body string) string {
	var (
		fenceChar byte
		fenceLen  int
		offset    int
	)
	for _, line := range strings.SplitAfter(body, "\n") {
		if ch, n, ok := FenceRun(line); ok {
			switch {
			case fenceChar == 0:
				fenceChar, fenceLen = ch, n
			case ch == fenceChar && n >= fenceLen:
				fenceChar, fenceLen = 0, 0
			}
		} else if fenceChar == 0 && strings.HasPrefix(line, "# ") {
			// The heading's own line starts at offset; the newline before it
			// belongs to the section body's end, matching the "\n# " terminator
			// the rest of the package uses.
			end := offset
			if end > 0 && body[end-1] == '\n' {
				end--
			}
			return body[:end]
		}
		offset += len(line)
	}
	return body
}

// FenceRun reports the fence marker a line opens or closes: at least three
// consecutive backticks or tildes as the line's first non-space characters.
func FenceRun(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

// cutSection returns the body after a header match, up to the earliest terminator.
func cutSection(text string, header *regexp.Regexp, terminators []string) (string, bool) {
	loc := header.FindStringIndex(text)
	if loc == nil {
		return "", false
	}
	body := text[loc[1]:]
	end := len(body)
	for _, terminator := range terminators {
		if idx := strings.Index(body, terminator); idx >= 0 && idx < end {
			end = idx
		}
	}
	return body[:end], true
}
