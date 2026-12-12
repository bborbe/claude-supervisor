// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

const (
	blockListPattern    = `(?m)^%s:\s*\n((?:[ \t]+-.*\n?)*)`
	metricsBlockPattern = `(?m)^%s:\s*\n((?:[ \t]+.*\n?)*)`
)

var (
	frontmatterRe    = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	wikilinkRe       = regexp.MustCompile(`\[\[(.+?)\]\]`)
	metricsSessionRe = regexp.MustCompile(`(?m)^[ \t]+-?\s*session_id:\s*(.*)$`)
	progressHeaderRe = regexp.MustCompile(`(?m)^# Progress\s*\n`)
	goalsHeaderRe    = regexp.MustCompile(`(?m)^## Goals\s*\n`)
	checkboxRe       = regexp.MustCompile(`^\s*-\s*\[([ xX/])\]`)
	struckRowRe      = regexp.MustCompile(`^\s*-\s*\[ \]\s*~~\[\[[^\]]+\]\]~~`)
	goalsItemRe      = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
)

// yamlNulls are YAML's null spellings. FMScalar is a raw regex with no YAML
// decoding, so a bare `null` reaches it as the four-character string "null".
var yamlNulls = map[string]bool{"": true, "~": true, "null": true, "Null": true, "NULL": true}

// keyedRe memoises the frontmatter patterns that are built from a key on every
// call.
//
// FMScalar, findScalarRest, findBlock and CheckboxCount each compile a pattern
// out of their argument, and a sweep pass calls them once per frontmatter field
// per task file, over every subject. Compiling the same handful of patterns
// hundreds of times a minute measured 13 % of the daemon's CPU in a 10 s
// profile, so the compile is memoised here.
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

// SplitFrontmatter returns the frontmatter body, or false when there is none.
func SplitFrontmatter(text string) (string, bool) {
	m := frontmatterRe.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// FMScalar reads one frontmatter scalar.
func FMScalar(fm, key string) string {
	re := compiledCached(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.*)$`)
	m := re.FindStringSubmatch(fm)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// FMSessionID reads a recorded session id, or "" when the field holds no id.
//
// A null-ish scalar is NO id, not the id "null". Quoted spellings collapse too:
// surrounding quotes are stripped first, so a quoted "null" is the same no-id.
func FMSessionID(fm, key string) string {
	value := strings.Trim(FMScalar(fm, key), `'"`)
	if yamlNulls[value] {
		return ""
	}
	return value
}

// FMMetricsSessionIDs returns every `session_id` under `metrics_sessions`, in file
// order.
func FMMetricsSessionIDs(fm, key string) []string {
	block := findBlock(fm, metricsBlockPattern, key)
	if block == "" {
		return []string{}
	}
	matches := metricsSessionRe.FindAllStringSubmatch(block, -1)
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		value := strings.Trim(strings.TrimSpace(m[1]), `'"`)
		if value != "" && !yamlNulls[value] {
			ids = append(ids, value)
		}
	}
	return ids
}

// SessionIDSet is the row's whole id set, in the reader's own order.
func SessionIDSet(fm string) []string {
	out := make([]string, 0, 2)
	seen := map[string]bool{}
	own := FMSessionID(fm, "claude_session_id")
	candidates := FMMetricsSessionIDs(fm, "metrics_sessions")
	if own != "" {
		candidates = append([]string{own}, candidates...)
	}
	for _, sid := range candidates {
		if !seen[sid] {
			seen[sid] = true
			out = append(out, sid)
		}
	}
	return out
}

// WikilinkTarget reduces one frontmatter list entry to the name it names.
//
// It is the map-side twin of FMWikilinks' per-entry handling: a caller that
// reads a page's frontmatter as a YAML map gets `[[Name]]` (or `'[[The Fleet”s
// …]]'`) and must arrive at the same `Name` a caller reading the raw text
// arrives at. Without it, admission compares `[[Name]]` against `Name`, matches
// nothing, and silently drops every row — the direction that closes sessions.
//
// A bare entry (no brackets) is returned trimmed and apostrophe-unescaped, which
// is what FMWikilinks' `splitScalarList`/`bareListItem` branches produce.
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
// frontmatter readers — FMWikilinks here and goalsOf in package pkg — read the
// wikilink TARGET out of that serialized text, so without this the target comes
// back still doubled and matches no page; "no page" is the direction that
// silently drops a row.
//
// ⚠️ Applied to the FRONTMATTER side of a name comparison, and only that side.
// DeclaredMembers reads markdown (`## Goals`), not YAML, so it never carries the
// escape and is deliberately not unescaped — the same asymmetry
// scripts/manager-predispatch.py states. A no-op for every name carrying no
// `”`, which is every other name in the vault.
func UnescapeApostrophes(name string) string {
	return strings.ReplaceAll(name, "''", "'")
}

// FMWikilinks returns every `[[...]]` under key, accepting all four shapes the
// vault writes: block list, inline flow list, quoted-wikilink scalar, and the
// bare-name scalar.
func FMWikilinks(fm, key string) []string {
	rest := findScalarRest(fm, key)
	if rest != "" && rest != "[]" {
		if found := wikilinkRe.FindAllStringSubmatch(rest, -1); len(found) > 0 {
			return collectGroups(found)
		}
		return splitScalarList(rest)
	}
	block := findBlock(fm, blockListPattern, key)
	if block == "" {
		return []string{}
	}
	out := make([]string, 0)
	for _, line := range strings.Split(block, "\n") {
		if hit := wikilinkRe.FindStringSubmatch(line); hit != nil {
			out = append(out, UnescapeApostrophes(hit[1]))
			continue
		}
		if item := bareListItem(line); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// FMList reads a frontmatter list under key, accepting both the `[[Name]]` and
// the bare `Name` shapes.
func FMList(fm, key string) []string {
	rest := findScalarRest(fm, key)
	if rest != "" && rest != "[]" {
		found := wikilinkRe.FindAllStringSubmatch(rest, -1)
		if len(found) == 0 {
			return splitScalarList(rest)
		}
		return collectGroups(found)
	}
	block := findBlock(fm, blockListPattern, key)
	if block == "" {
		return []string{}
	}
	out := make([]string, 0)
	for _, line := range strings.Split(block, "\n") {
		item := strings.TrimSpace(line)
		item = strings.TrimSpace(strings.TrimLeft(item, "-"))
		item = strings.Trim(item, `'"`)
		if hit := wikilinkRe.FindStringSubmatch(item); hit != nil {
			item = hit[1]
		}
		if item != "" {
			out = append(out, UnescapeApostrophes(item))
		}
	}
	return out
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
func ProgressTail(text string) string {
	body, ok := cutProgressSection(text)
	if !ok {
		return ""
	}
	lines := strings.Split(body, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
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

// DeclaredMembers reads a topic page's `## Goals` list — declared membership,
// never inferred.
//
// Only `- [[...]]` list items count. A `###` sub-heading does NOT end the section;
// the next `##` or `#` does. No `## Goals` section is an error.
func DeclaredMembers(topicPath string) ([]string, error) {
	ctx := context.Background()
	raw, err := os.ReadFile(topicPath)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read topic page %s", topicPath)
	}
	return declaredMembersFrom(string(raw))
}

// declaredMembersFrom returns a topic page's declared members from text already
// read.
//
// It is split out so ResolveSubject can read the topic page ONCE: the same text
// decides the page's `page_type` and yields its members, where the two used to be
// two reads of the same bytes on every subject, every tick.
func declaredMembersFrom(text string) ([]string, error) {
	ctx := context.Background()
	body, ok := cutSection(text, goalsHeaderRe, []string{"\n## ", "\n# "})
	if !ok {
		return nil, errors.Errorf(ctx, "no `## Goals` section in the topic page")
	}
	members := make([]string, 0)
	for _, line := range strings.Split(body, "\n") {
		if hit := goalsItemRe.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members, nil
}

// Task carries the frontmatter-derived fields `read_task` returns, plus the two
// enrichment inputs the digest reads.
type Task struct {
	// ID is the row's index id, which is how a body and the frontmatter fields
	// the list projection omits are read back. Empty on a row parsed from disk
	// (ParseTask has only the filename), and on a caller's hand-built fixture.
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
	ProgressHash string
	Met          string
	Mtime        time.Time
	// Liveness and Stuck are set by a later enrichment pass. They default to
	// "none" and false, which is what the digest uses for a caller that has not
	// enriched them (the fixture calls the digest before enrichment).
	Liveness string
	Stuck    bool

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

// ParseTask parses a task page, returning false when there is no frontmatter.
func ParseTask(name, text string, mtime time.Time) (Task, bool) {
	task, ok := ParseTaskFrontmatter(name, text, mtime)
	if !ok {
		return Task{}, false
	}
	task.ProgressHash = ProgressHash(text)
	task.Met = CheckboxCount(text, "")
	return task, true
}

// ParseTaskFrontmatter parses only the frontmatter, leaving the body-derived
// fields (ProgressHash, Met) zero.
//
// Admission and the vault-wide status map read nothing outside the frontmatter,
// so a caller that needs only those answers can skip the body entirely — see
// ReadTaskShallow.
func ParseTaskFrontmatter(name, text string, mtime time.Time) (Task, bool) {
	fm, ok := SplitFrontmatter(text)
	if !ok {
		return Task{}, false
	}
	return Task{
		Name:            name,
		Status:          FMScalar(fm, "status"),
		Mode:            spawnMode(fm),
		Phase:           FMScalar(fm, "phase"),
		OperatorFlagged: operatorFlagged(fm),
		Role:            FMScalar(fm, "role"),
		Session:         FMSessionID(fm, "claude_session_id"),
		SessionIDs:      SessionIDSet(fm),
		Goals:           FMWikilinks(fm, "goals"),
		BlockedBy:       FMList(fm, "blocked_by"),
		DeferDate:       normaliseDeferDate(FMScalar(fm, "defer_date")),
		DeclaredWait:    strings.Trim(FMScalar(fm, "declared_wait"), `'"`),
		Mtime:           mtime,
	}, true
}

// spawnMode reads the row's spawn mode, normalised to the two the spawn layer accepts.
//
// A value outside `interactive` / `headless` is normalised to `interactive` — the
// fleet default — rather than passed through: the spawn layer refuses a third
// value, so copying one through would turn a page typo into a failed spawn.
//
// The rule itself lives in SpawnModeValue, which the map-side readers call too:
// one definition, so the text path and the index path cannot drift apart.
func spawnMode(fm string) string {
	return SpawnModeValue(FMScalar(fm, "mode"))
}

// ReadTask reads one task page and its mtime.
//
// The mtime comes from `fstat` on the descriptor that was just read, never a
// second stat on the path: the path could be replaced between the two calls. An
// unreadable file returns false with a nil error, matching the reference.
func ReadTask(ctx context.Context, path string) (Task, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return Task{}, false, nil
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(file)
	if err != nil {
		return Task{}, false, nil
	}
	info, err := file.Stat()
	if err != nil {
		return Task{}, false, nil
	}
	name := strings.TrimSuffix(filepath.Base(path), ".md")
	task, ok := ParseTask(name, string(raw), info.ModTime())
	if !ok {
		return Task{}, false, nil
	}
	return task, true, nil
}

// frontmatterHeadLimit bounds how many leading bytes ReadTaskShallow reads to
// find a page's frontmatter.
//
// It must stay well below the average page size or it buys nothing: the fleet's
// task pages average ~14 KB, so a 32 KB bound read every byte of almost every
// page and the scan's cost did not move. 4 KB covers the frontmatter of nearly
// every page (the long `goals:`/`blocked_by:` lists run to a couple of KB) while
// reading roughly a quarter of the bytes a full read does. A page whose block
// does not close inside the bound falls back to a full read, so the bound trades
// speed, never correctness.
const frontmatterHeadLimit = 4 * 1024

// ReadTaskShallow reads only as much of a task page as its frontmatter needs,
// returning the same Task ParseTaskFrontmatter builds — with ProgressHash and
// Met left zero because the body was never read.
//
// Admission (`admits` reads only Name and Goals) and the vault-wide status map
// (status is frontmatter) need nothing outside the frontmatter, so a scan that
// only filters can use this and skip the body. That is what makes a scan of
// ~14,000 task pages read a few MB instead of the whole vault's ~200 MB.
//
// A page with no frontmatter, or one whose block does not close inside
// frontmatterHeadLimit, is answered by a full ReadTask so the result is never
// narrower than ParseTask's.
func ReadTaskShallow(ctx context.Context, path string) (Task, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return Task{}, false, nil
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, frontmatterHeadLimit)
	n, err := io.ReadFull(file, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return Task{}, false, nil
	}
	if _, ok := SplitFrontmatter(string(head[:n])); !ok {
		// No closing delimiter inside the bound: either the page has no
		// frontmatter at all, or its block is larger than the bound. A full read
		// settles both, and answers identically to ParseTask.
		return ReadTask(ctx, path)
	}
	info, err := file.Stat()
	if err != nil {
		return Task{}, false, nil
	}
	name := strings.TrimSuffix(filepath.Base(path), ".md")
	task, ok := ParseTaskFrontmatter(name, string(head[:n]), info.ModTime())
	if !ok {
		return Task{}, false, nil
	}
	return task, true, nil
}

// operatorFlagged reads the operator-set flag, matching the supervisor's
// strict YAML-boolean predicate.
//
// The rule itself lives in OperatorFlaggedValue, which the map-side readers call
// too: one definition, so the text path and the index path cannot drift apart.
func operatorFlagged(fm string) bool {
	return OperatorFlaggedValue(FMScalar(fm, "flag"), FMScalar(fm, "flag_set_by"))
}

// findScalarRest returns the raw text after `key:` on its own line.
func findScalarRest(fm, key string) string {
	re := compiledCached(`(?m)^` + regexp.QuoteMeta(key) + `:(.*)$`)
	m := re.FindStringSubmatch(fm)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// findBlock returns the indented block under `key:`, or "".
func findBlock(fm, pattern, key string) string {
	re := compiledCached(fmt.Sprintf(pattern, regexp.QuoteMeta(key)))
	m := re.FindStringSubmatch(fm)
	if m == nil {
		return ""
	}
	return m[1]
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

// bareListItem reduces a bracketless `goals:` item to its page name.
func bareListItem(line string) string {
	value := strings.TrimSpace(line)
	previous := ""
	for previous != value {
		previous = value
		value = strings.TrimSpace(value)
		for strings.HasPrefix(value, "-") {
			value = strings.TrimSpace(value[1:])
		}
		for len(value) >= 2 && value[0] == value[len(value)-1] &&
			(value[0] == '\'' || value[0] == '"') {
			value = strings.TrimSpace(value[1 : len(value)-1])
		}
	}
	if idx := strings.IndexByte(value, '|'); idx >= 0 {
		value = value[:idx]
	}
	if idx := strings.IndexByte(value, '#'); idx >= 0 {
		value = value[:idx]
	}
	return UnescapeApostrophes(strings.TrimSpace(value))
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
		if ch, n, ok := fenceRun(line); ok {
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

// fenceRun reports the fence marker a line opens or closes: at least three
// consecutive backticks or tildes as the line's first non-space characters.
func fenceRun(line string) (byte, int, bool) {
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
