// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// This file is the pure half of the next-focus port: the parsers, the
// ranking arithmetic and the render. The IO half lives in rank_io.go.

var (
	fmLinePattern        = regexp.MustCompile(`^([a-z_]+):\s*(.*)$`)
	fmItemPattern        = regexp.MustCompile(`^\s+-\s+(.*)$`)
	sharePattern         = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*$`)
	numberedItemPattern  = regexp.MustCompile(`^(\d+)\.\s+(.*)$`)
	quarterlyHeadPattern = regexp.MustCompile(`^\*\*🚀 .*Objectives`)
	yearlySectionPattern = regexp.MustCompile(`^##\s+\d{4}\s+Targets`)
	yearlyNextPattern    = regexp.MustCompile(`^##\s+[^#]`)
	yearlyItemPattern    = regexp.MustCompile(`^###\s+(.*)$`)
	deferredHeadPattern  = regexp.MustCompile(`(?i)^#{1,2}\s+Explicitly Deferred\b`)
	anyHeadingPattern    = regexp.MustCompile(`^#{1,6}\s`)
	bulletPattern        = regexp.MustCompile(`^\s*[-*+]\s`)
	embedPattern         = regexp.MustCompile(`!\[\[[^\]]*\]\]`)
	nonSlugPattern       = regexp.MustCompile(`[^a-z0-9]+`)
)

// ParseFrontmatter reads the leading `---` block only and reports whether the page's
// operator flag admits it (the `_approved` key the Python injected).
//
// Frontmatter-only on purpose: task bodies quote these keys in prose, so a whole-file
// scan reads a row as parked on the strength of a sentence about parking.
func ParseFrontmatter(text string) (map[string]string, bool) {
	out := map[string]string{}
	if !strings.HasPrefix(text, "---\n") {
		return out, false
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return out, false
	}
	block := text[4 : 4+end]
	pending := ""
	for _, line := range splitLines(block) {
		if item := fmItemPattern.FindStringSubmatch(line); item != nil && pending != "" {
			more := trimQuotes(item[1])
			out[pending] = joinNonEmpty(out[pending], more)
			continue
		}
		if match := fmLinePattern.FindStringSubmatch(line); match != nil {
			key := match[1]
			value := trimQuotes(match[2])
			out[key] = value
			if value == "" {
				pending = key
			} else {
				pending = ""
			}
			continue
		}
		pending = ""
	}
	return out, pkg.FlagAdmits(block, "task")
}

// trimQuotes mirrors Python's `.strip('"').strip("'")` — the two quotes are stripped in
// that order, never as one combined set.
func trimQuotes(text string) string {
	return strings.Trim(strings.Trim(strings.TrimSpace(text), `"`), `'`)
}

func joinNonEmpty(existing, more string) string {
	if existing == "" {
		return more
	}
	if more == "" {
		return existing
	}
	return existing + ", " + more
}

// PeriodKeys is the four current plan keys for day: ISO week, month, quarter, year.
func PeriodKeys(day time.Time) map[string]string {
	return map[string]string{
		"weekly":    IsoWeek(day),
		"monthly":   fmt.Sprintf("%d-%02d", day.Year(), int(day.Month())),
		"quarterly": fmt.Sprintf("%d-Q%d", day.Year(), (int(day.Month())-1)/3+1),
		"yearly":    fmt.Sprintf("%d", day.Year()),
	}
}

// WeekBounds is the Monday..Sunday ISO dates of the week containing day.
func WeekBounds(day time.Time) (string, string) {
	weekday := (int(day.Weekday()) + 6) % 7
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC).
		AddDate(0, 0, -weekday)
	return start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02")
}

// ParseShare turns `"35.0%"` into 35.0. Anything else is not a share — never a silent 0.
func ParseShare(raw string) (float64, bool) {
	match := sharePattern.FindStringSubmatch(raw)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// parseWeeklyItems adapts the shared ParseWeekly to the planItem shape.
func parseWeeklyItems(text string) []planItem {
	rows := ParseWeekly(text)
	out := make([]planItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, planItem(row))
	}
	return out
}

// ParseMonthly reads `## Must / Should / Could` numbered items.
func ParseMonthly(text string) []planItem {
	var rows []planItem
	bucket := false
	for i, line := range splitLines(text) {
		if strings.HasPrefix(line, "## ") {
			bucket = strings.Contains(line, "Must") ||
				strings.Contains(line, "Should") || strings.Contains(line, "Could")
			continue
		}
		if !bucket {
			continue
		}
		match := numberedItemPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		names := firstOnly(wikilinks(match[2]))
		if len(names) > 0 {
			rows = append(rows, planItem{
				Title: truncateRunes(match[2], 80), Line: i + 1, Names: names,
			})
		}
	}
	return rows
}

// ParseQuarterly reads the `🚀 Objectives` numbered list.
func ParseQuarterly(text string) []planItem {
	var rows []planItem
	inside := false
	for i, line := range splitLines(text) {
		if quarterlyHeadPattern.MatchString(line) || strings.Contains(line, "Objectives (projects)") {
			inside = true
			continue
		}
		if inside && strings.HasPrefix(line, "# ") {
			inside = false
		}
		if !inside {
			continue
		}
		match := numberedItemPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		names := firstOnly(wikilinks(match[2]))
		if len(names) > 0 {
			rows = append(rows, planItem{
				Title: truncateRunes(match[2], 80), Line: i + 1, Names: names,
			})
		}
	}
	return rows
}

// ParseYearly reads `## <year> Targets` subsections — one row per subsection, cited at
// its heading, taking the subsection's first wikilink.
func ParseYearly(text string) []planItem {
	var rows []planItem
	inside := false
	cur := -1
	for i, line := range splitLines(text) {
		if yearlySectionPattern.MatchString(line) {
			inside, cur = true, -1
			continue
		}
		if inside && yearlyNextPattern.MatchString(line) {
			inside, cur = false, -1
		}
		if !inside {
			continue
		}
		if match := yearlyItemPattern.FindStringSubmatch(line); match != nil {
			rows = append(rows, planItem{Title: strings.TrimSpace(match[1]), Line: i + 1})
			cur = len(rows) - 1
			continue
		}
		if cur >= 0 && len(rows[cur].Names) == 0 {
			if links := wikilinks(line); len(links) > 0 {
				rows[cur].Names = links[:1]
			}
		}
	}
	out := make([]planItem, 0, len(rows))
	for _, row := range rows {
		if len(row.Names) > 0 {
			out = append(out, row)
		}
	}
	return out
}

// ParseDeferred reads the names listed under `# Explicitly Deferred`, the heading line
// and whether the section is present. The section ends at the next heading or at the
// `---` rule that closes it — a reader running to end-of-file swallows later sections.
func ParseDeferred(text string) ([]DeferredName, int, bool) {
	var rows []DeferredName
	inside := false
	heading := 0
	for i, line := range splitLines(text) {
		if deferredHeadPattern.MatchString(line) {
			inside, heading = true, i+1
			continue
		}
		if !inside {
			continue
		}
		if anyHeadingPattern.MatchString(line) || strings.TrimSpace(line) == "---" {
			break
		}
		if !bulletPattern.MatchString(line) {
			continue
		}
		cleaned := embedPattern.ReplaceAllString(line, "")
		for _, name := range wikilinks(cleaned) {
			rows = append(rows, DeferredName{Name: name, Line: i + 1})
		}
	}
	return rows, heading, inside
}

func firstOnly(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return names[:1]
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

// CardKey is the dedup key for one proposal card — stable across rounds, distinct per
// item. The 8-char digest of the raw name keeps `A B` and `A-B` apart, whose slugs
// collide.
func CardKey(vault, kind, name string) string {
	slug := strings.Trim(nonSlugPattern.ReplaceAllString(
		strings.ToLower(filepath.Base(vault)), "-"), "-")
	item := strings.Trim(nonSlugPattern.ReplaceAllString(strings.ToLower(name), "-"), "-")
	sum := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%s%s:%s:%s-%x", ProposalPrefix, slug, kind, item, sum[:4])
}

// Candidate builds one row. A `phase: todo` row that is not operator-approved carries
// NO action field — the key's absence is the rule, not an empty value.
func Candidate(name, kind string, fm map[string]string, approved bool, source RankSource, why string) RankCandidate {
	phase := fm["phase"]
	status := fm["status"]
	row := RankCandidate{
		Kind: kind, Name: name, Source: source, Why: why,
		Phase: phase, Status: status,
		NeedsApproval: phase == "todo" && !approved,
	}
	if !row.NeedsApproval {
		row.Action = "/supervisor:open " + openqueue.ShlexQuote(name)
	}
	return row
}

// RenderRank is the block the round pastes into the readings output.
func RenderRank(result *RankResult) string {
	lines := []string{rankHead(result.Capacity)}
	for _, d := range result.ObjectiveDeficits {
		lines = append(lines, fmt.Sprintf("  deficit %s: %+.1f%% (stated %.1f%%, actual %.1f%%)",
			d.Name, d.Deficit, d.Stated, d.Actual))
	}
	switch result.DeficitState {
	case "unread", "unavailable", "empty":
		lines = append(lines, "  deficits: "+result.DeficitState)
	}
	for _, row := range result.Candidates {
		lines = append(lines, renderCandidateRow(row))
	}
	if len(result.Candidates) == 0 {
		notes := result.Notes
		if len(notes) == 0 {
			notes = []string{"plans empty"}
		}
		lines = append(lines, "  (no candidate: "+strings.Join(notes, "; ")+")")
	}
	if len(result.Overflow) > 0 {
		lines = append(lines, fmt.Sprintf("  left for the next round (cap %d)", RankCap))
	}
	if len(result.Proposed) > 0 {
		lines = append(lines, "Proposed for this week's plan:")
		for _, row := range result.Proposed {
			lines = append(lines, fmt.Sprintf("  - %s — %s", row.Name, row.Why))
		}
	}
	if len(result.ProposedOverflow) > 0 {
		lines = append(lines, namedLine("  left for the next round (cap %d): ",
			ProposalCap, result.ProposedOverflow))
	}
	if len(result.ProposedWithheld) > 0 {
		lines = append(lines, namedLine("  withheld at the per-objective cap (%d): ",
			CapPerObjective, result.ProposedWithheld))
	}
	if result.Alerts == "unread" || result.Alerts == "unavailable" {
		lines = append(lines, "  alerts: "+result.Alerts)
	}
	for _, note := range result.Notes {
		lines = append(lines, "  note: "+note)
	}
	return strings.Join(lines, "\n")
}

func rankHead(capacity RankCapacity) string {
	switch {
	case capacity.Live == nil || capacity.Target == nil:
		return "Next focus: held — workers unknown"
	case *capacity.Target == 0:
		return fmt.Sprintf("Next focus (%d/unlimited)", *capacity.Live)
	case !capacity.BelowCap:
		return fmt.Sprintf("Next focus: held — at target (%d/%d)", *capacity.Live, *capacity.Target)
	default:
		return fmt.Sprintf("Next focus (%d/%d)", *capacity.Live, *capacity.Target)
	}
}

func renderCandidateRow(row RankCandidate) string {
	tag := row.Source.File
	if row.Source.Period != "due-today" {
		tag = fmt.Sprintf("%s:%d", row.Source.File, row.Source.Line)
	}
	mark := ""
	if row.Reserved {
		mark = " [reserved: furthest below]"
	}
	if row.NeedsApproval {
		return fmt.Sprintf("  %d. %s%s — needs your approval — %s", row.Rank, row.Name, mark, tag)
	}
	return fmt.Sprintf("  %d. %s%s — %s — %s", row.Rank, row.Name, mark, tag, row.Why)
}

// namedLine renders the first five names and counts the rest, never a bare count.
func namedLine(prefix string, capValue int, names []string) string {
	shown := names
	if len(shown) > 5 {
		shown = shown[:5]
	}
	tail := ""
	if rest := len(names) - 5; rest > 0 {
		tail = fmt.Sprintf(" and %d more", rest)
	}
	return fmt.Sprintf(prefix, capValue) + strings.Join(shown, ", ") + tail
}

func dedupeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// sortKeys returns a map's keys sorted, the deterministic charge order the
// per-objective cap uses.
func sortKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
