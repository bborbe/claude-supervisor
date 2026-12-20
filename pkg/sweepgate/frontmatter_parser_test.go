// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

// The raw-text frontmatter reader lives in TEST files only.
//
// Production reads task rows through the vault-api task source (pkg/task_source_vaultapi.go)
// and task_map.go's TaskFromRow / TaskFromPage. The text reader is kept here as the
// parity oracle: tasksource_parity_test.go reads the same fixture pages once through
// this reader and once through a real YAML decode (yamlTaskSource), so a field the
// map path drops shows up as a diff rather than as agreement. The SC1 probes exclude
// *_test.go, so no production file carries a frontmatter parse.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	blockListPattern    = `(?m)^%s:\s*\n((?:[ \t]+-.*\n?)*)`
	metricsBlockPattern = `(?m)^%s:\s*\n((?:[ \t]+.*\n?)*)`
)

var (
	frontmatterRe    = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	metricsSessionRe = regexp.MustCompile(`(?m)^[ \t]+-?\s*session_id:\s*(.*)$`)
)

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
