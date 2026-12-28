// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetscreen builds the fleet round's one-screen chat print (`<round>.screen`)
// from the full render (`<round>.render`) and the manager's open-items ledger.
//
// The full render stays on disk as the archive. The screen is the only thing the manager
// prints, so the manager never reads `<round>.render` into context.
package fleetscreen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	// MaxLines is the short-form line cap (SC1).
	MaxLines = 40
	// MaxBytes is the short-form byte cap (SC1).
	MaxBytes = 4096

	maxSummaryRunes = 160
	maxTokenRunes   = 400
)

// tailSentinels are the manager-receipt verdict prefixes AppendTail preserves.
var tailSentinels = []string{
	"INCOMPLETE ROUND",
	"ROUND OVER BUDGET",
	"NO-ARTIFACT ROUND",
	"REFUSED LEG",
	"debt: ",
	"skipped: ",
}

// TokenPattern is the seven-token match list the short form must preserve (SC4). It is the
// same regex the round's check uses over `<round>.render` and `<round>.screen`.
var TokenPattern = regexp.MustCompile(
	`INCOMPLETE ROUND|ROUND OVER BUDGET|debt: |skipped: |: refused|not-run|UNKNOWN \(pass not run\)`)

// LedgerItem is one open-items ledger entry.
type LedgerItem struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	State      string `json:"state"`
	CardItemID string `json:"card_item_id"`
	Task       string `json:"task"`
}

// Ledger is the manager session's open-items ledger file.
type Ledger struct {
	Items []LedgerItem `json:"items"`
}

// Input is everything Render needs.
type Input struct {
	Round      string
	RenderPath string
	Render     string
	Ledger     []LedgerItem
	// LedgerOK is false when the ledger could not be read; the render's section 4 is then
	// the only operator-item population and every such item is reported uncarded.
	LedgerOK bool
	// BoardIDs is the set of open attention card ids. nil means the board could not be
	// read, so no item claims a card and every item is reported uncarded.
	BoardIDs map[string]bool
}

// DecodeLedger decodes the open-items ledger JSON.
func DecodeLedger(data []byte) (Ledger, error) {
	var l Ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return Ledger{}, fmt.Errorf("parse ledger: %w", err)
	}
	return l, nil
}

// DecodeBoardIDs decodes the attention board's open-card list (the JSON array the
// `/api/1.0/attention/board` endpoint returns) into a set of item ids.
func DecodeBoardIDs(data []byte) (map[string]bool, error) {
	var rows []struct {
		ItemID string `json:"item_id"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("parse board: %w", err)
	}
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.ItemID != "" {
			ids[row.ItemID] = true
		}
	}
	return ids, nil
}

// FetchBoardIDs reads the attention store's open-card list. An error means the board could
// not be read, and Render then claims no card for any item.
func FetchBoardIDs(base string) (map[string]bool, error) {
	if base == "" {
		base = os.Getenv("ATTENTION_STORE_URL")
	}
	if base == "" {
		base = "http://localhost:18080"
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(strings.TrimRight(base, "/") + "/api/1.0/attention/board")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return DecodeBoardIDs(body)
}

// Section4Rows returns the non-empty rows under the render's canonical
// `## 📋 Open with the operator` heading.
func Section4Rows(render string) []string {
	return section4Rows(strings.Split(NormalizeHeadings(render), "\n"))
}

// RowID returns the ledger id prefix of a section-4 row (`aaaa1111 · …`).
func RowID(row string) string {
	return rowID(row)
}

// TokenCount returns the number of lines in text matching TokenPattern.
func TokenCount(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if TokenPattern.MatchString(line) {
			n++
		}
	}
	return n
}

// Render builds the one-screen short form. ErrOverflow is returned when the operator items
// and tail verdicts do not fit the cap even after packing; the screen then carries the
// overflow line naming the render path.
func Render(in Input) (string, error) {
	in.Render = NormalizeHeadings(in.Render)
	renderLines := strings.Split(in.Render, "\n")

	header := fmt.Sprintf("Fleet round %s · render: %s", in.Round, in.RenderPath)
	changed := "changed: " + changedSummary(renderLines)
	done := "done: " + doneSummary(renderLines)

	lines := []string{header, changed, done}
	lines = append(lines, operatorLines(in, renderLines)...)
	for _, line := range tokenLines(renderLines) {
		lines = append(lines, strings.TrimSpace(line))
	}
	screen, fits := fit(lines)
	if !fits {
		return screen, ErrOverflow
	}
	return screen, nil
}

// shortenTokenLine truncates a render line to max runes but never before the end of its
// first token match, so the copied line still matches TokenPattern and the SC4 count stays
// equal to the render's.
func shortenTokenLine(line string, max int) string {
	r := []rune(line)
	if len(r) <= max {
		return line
	}
	if loc := TokenPattern.FindStringIndex(line); loc != nil {
		// Convert the byte offset of the match end into a rune offset.
		matchEndRunes := len([]rune(line[:loc[1]]))
		if matchEndRunes+1 > max {
			max = matchEndRunes + 1
		}
	}
	return truncateRunes(line, max)
}

// changedSummary renders the round's what-changed content from the classification line and
// the non-progressing rows under the canonical `## Classification (non-progressing)` heading.
func changedSummary(renderLines []string) string {
	classification := ""
	rows := 0
	inClassification := false
	for _, line := range renderLines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "CLASSIFICATION ") {
			classification = strings.TrimSpace(strings.TrimPrefix(t, "CLASSIFICATION"))
			continue
		}
		if strings.TrimRight(line, " \t\r") == "## Classification (non-progressing)" {
			inClassification = true
			continue
		}
		if !inClassification {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			inClassification = false
			continue
		}
		if t == "" {
			continue
		}
		rows++
	}
	if classification == "" && rows == 0 {
		return "(none)"
	}
	parts := []string{}
	if classification != "" {
		parts = append(parts, neutralizeTokens(classification))
	}
	parts = append(parts, fmt.Sprintf("%d non-progressing row(s)", rows))
	return strings.Join(parts, " · ")
}

// doneSummary renders the round's what-was-done content from the drive leg's summary lines.
func doneSummary(renderLines []string) string {
	parts := []string{}
	for _, line := range renderLines {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "Sent: "):
			parts = append(parts, "sent "+strings.TrimSpace(strings.TrimPrefix(t, "Sent:")))
		case strings.HasPrefix(t, "Skipped: "):
			parts = append(parts, "skipped "+firstToken(strings.TrimSpace(strings.TrimPrefix(t, "Skipped:"))))
		case strings.HasPrefix(t, "Closed: "):
			parts = append(parts, "closed "+firstToken(strings.TrimSpace(strings.TrimPrefix(t, "Closed:"))))
		case strings.HasPrefix(t, "nudges: "):
			parts = append(parts, t)
		case strings.HasPrefix(t, "freeable-tabs: ") && strings.Contains(t, "acted"):
			if m := regexp.MustCompile(`acted (\d+)`).FindStringSubmatch(t); len(m) == 2 {
				parts = append(parts, "freeable-tabs acted "+m[1])
			}
		}
	}
	if len(parts) == 0 {
		return "(none)"
	}
	return neutralizeTokens(strings.Join(parts, " · "))
}

// operatorLines renders the operator block: exactly one `operator: ` line, then one
// `card:` or `uncarded:` line per operator-only item.
func operatorLines(in Input, renderLines []string) []string {
	open := []LedgerItem{}
	for _, item := range in.Ledger {
		if item.State == "" || item.State == "open" {
			open = append(open, item)
		}
	}
	// Section-4 rows absent from the ledger must still be represented (uncarded).
	ledgerIDs := map[string]bool{}
	for _, item := range open {
		ledgerIDs[item.ID] = true
	}
	type extra struct{ id, text string }
	var extras []extra
	for _, row := range section4Rows(renderLines) {
		id := rowID(row)
		if id == "" || ledgerIDs[id] {
			continue
		}
		extras = append(extras, extra{id: id, text: row})
	}

	total := len(open) + len(extras)
	if total == 0 {
		return []string{"operator: (none)"}
	}
	out := []string{fmt.Sprintf("operator: %d item(s)", total)}
	for _, item := range open {
		summary := summaryText(item.Text)
		if item.CardItemID != "" && in.BoardIDs != nil && in.BoardIDs[item.CardItemID] {
			out = append(out, fmt.Sprintf("card: %s %s — %s", item.CardItemID, item.ID, summary))
		} else {
			out = append(out, fmt.Sprintf("uncarded: %s — %s", item.ID, summary))
		}
	}
	for _, e := range extras {
		out = append(out, fmt.Sprintf("uncarded: %s — %s", e.id, summaryText(e.text)))
	}
	return out
}

// summaryText renders a free-text summary on one line with the seven-token phrases broken
// up, so a summary cannot add a token match the render does not have (SC4 count equality).
func summaryText(s string) string {
	return truncateRunes(neutralizeTokens(oneLine(s)), maxSummaryRunes)
}

// neutralizeTokens breaks up every seven-token phrase so a synthesized line (changed, done,
// operator, card, uncarded) cannot add a token match the render does not have.
func neutralizeTokens(s string) string {
	r := strings.NewReplacer(
		"INCOMPLETE ROUND", "INCOMPLETE-ROUND",
		"ROUND OVER BUDGET", "ROUND-OVER-BUDGET",
		"UNKNOWN (pass not run)", "UNKNOWN(pass not run)",
		"debt: ", "debt : ",
		"skipped: ", "skipped : ",
		": refused", ":refused",
		"not-run", "not\u2011run",
	)
	return r.Replace(s)
}

// tokenLines returns every render line matching the seven-token pattern.
func tokenLines(renderLines []string) []string {
	out := []string{}
	for _, line := range renderLines {
		if TokenPattern.MatchString(line) {
			out = append(out, line)
		}
	}
	return out
}

// section4Rows returns the non-empty rows under the canonical `## 📋 Open with the operator`
// heading, excluding `(none open)`.
func section4Rows(renderLines []string) []string {
	out := []string{}
	in := false
	for _, line := range renderLines {
		t := strings.TrimSpace(line)
		if !in {
			if strings.TrimRight(line, " \t\r") == "## 📋 Open with the operator" {
				in = true
			}
			continue
		}
		if strings.HasPrefix(line, "## ") {
			break
		}
		if t == "" || t == "(none open)" {
			continue
		}
		out = append(out, t)
	}
	return out
}

// rowID returns the ledger id prefix of a section-4 row (`aaaa1111 · …`).
func rowID(row string) string {
	t := strings.TrimSpace(row)
	if t == "" {
		return ""
	}
	if idx := strings.Index(t, " ·"); idx > 0 {
		return strings.TrimSpace(t[:idx])
	}
	if idx := strings.Index(t, " "); idx > 0 {
		return t[:idx]
	}
	return t
}

// isRawNumberedHeading matches a numbered section heading at column 0 only — the render's
// own sections are unindented, while the `Next focus` list carries indented `1.`…`N.` rows
// that must not be read as headings.
func isRawNumberedHeading(line string) bool {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return false
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(line) && line[i] == '.' && line[i+1] == ' '
}

func firstToken(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return s
	}
	return fields[0]
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// overflowPrefix marks a screen whose mandatory operator items and tail verdicts could not
// fit the cap even after packing and shortening.
const overflowPrefix = "truncated: could not fit all operator items and tail verdicts"

// ErrOverflow is returned when the mandatory lines cannot fit the screen cap.
var ErrOverflow = errors.New("fleet-screen: operator items and tail verdicts do not fit the screen cap")

// ScreenOverflow reports whether a screen carries the overflow marker.
func ScreenOverflow(screen string) bool {
	for _, line := range strings.Split(screen, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), overflowPrefix) {
			return true
		}
	}
	return false
}

// tailVerdictPrefixes are the manager-receipt verdict families that are never omitted.
var tailVerdictPrefixes = []string{
	"INCOMPLETE ROUND",
	"ROUND OVER BUDGET",
	"NO-ARTIFACT ROUND",
	"REFUSED LEG",
}

// isTailVerdict reports whether line is one of the never-omitted tail verdicts.
func isTailVerdict(line string) bool {
	for _, prefix := range tailVerdictPrefixes {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// tokenKind names the seven-token kind of a line, or "" when it matches none. The labels
// never match TokenPattern themselves, so a `truncated:` note naming them cannot add a
// token match.
func tokenKind(line string) string {
	switch {
	case strings.HasPrefix(line, "INCOMPLETE ROUND"):
		return "INCOMPLETE ROUND"
	case strings.HasPrefix(line, "ROUND OVER BUDGET"):
		return "ROUND OVER BUDGET"
	case TokenPattern.MatchString(line):
		switch {
		case strings.Contains(line, "debt: "):
			return "debt"
		case strings.Contains(line, "skipped: "):
			return "skipped"
		case strings.Contains(line, ": refused"):
			return "refused"
		case strings.Contains(line, "not-run"):
			return "notrun"
		case strings.Contains(line, "UNKNOWN (pass not run)"):
			return "unknown-pass"
		}
	}
	return ""
}

// fit enforces MaxLines and MaxBytes, including the trailing newline, and reports whether
// the screen fits. The header, changed:, done:, the operator: line and the tail verdicts are
// never omitted. Operator items are never omitted either: when space is short several card
// ids (or several uncarded titles) are packed onto one line. Only other token lines may be
// omitted, repeated debt: lines first, keeping at least one line of each token kind — and
// that omission is reported in a `truncated:` line naming the count per kind. If the packed
// operator items and tail verdicts still do not fit, the screen carries an overflow line
// naming the render path and the caller exits non-zero.
func fit(lines []string) (string, bool) {
	lines = append([]string(nil), lines...)
	measure := func(ls []string) (int, int) {
		text := strings.Join(ls, "\n") + "\n"
		return len(ls), len(text)
	}
	over := func(ls []string) bool {
		n, b := measure(ls)
		return n > MaxLines || b > MaxBytes
	}
	isOperatorItem := func(line string) bool {
		return strings.HasPrefix(line, "card: ") || strings.HasPrefix(line, "uncarded: ")
	}
	isPackedOperator := func(line string) bool {
		return strings.Contains(line, " · card: ") || strings.Contains(line, " · uncarded: ")
	}
	isToken := func(line string) bool {
		return TokenPattern.MatchString(line) || isTailVerdict(line)
	}
	omittable := func(line string) bool {
		return !isTailVerdict(line) && !isOperatorItem(line) &&
			!strings.HasPrefix(line, "changed: ") && !strings.HasPrefix(line, "done: ") &&
			!strings.HasPrefix(line, "operator: ") && tokenKind(line) != ""
	}
	shortened := 0
	omittedKinds := map[string]int{}
	omittedTotal := 0
	shortenNonOperator := func(limit int) {
		for i := 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], "operator: ") || strings.HasPrefix(lines[i], "truncated: ") ||
				isOperatorItem(lines[i]) {
				continue
			}
			if len([]rune(lines[i])) <= limit {
				continue
			}
			before := lines[i]
			if isToken(lines[i]) {
				lines[i] = shortenTokenLine(lines[i], limit)
			} else {
				lines[i] = truncateRunes(lines[i], limit)
			}
			if lines[i] != before {
				shortened++
			}
		}
	}
	// shortenOperator shortens the summary of unpacked operator lines only — a packed line
	// carries several ids and is shortened per item by pack instead.
	shortenOperator := func(limit int) {
		for i := 1; i < len(lines); i++ {
			if !isOperatorItem(lines[i]) || isPackedOperator(lines[i]) {
				continue
			}
			before := lines[i]
			lines[i] = shortenOperatorLine(lines[i], limit)
			if lines[i] != before {
				shortened++
			}
		}
	}
	for i := 1; i < len(lines); i++ {
		if isToken(lines[i]) && len([]rune(lines[i])) > maxTokenRunes {
			lines[i] = shortenTokenLine(lines[i], maxTokenRunes)
			shortened++
		}
	}
	omitOne := func(ls []string) ([]string, string, bool) {
		for _, kind := range []string{"debt", "skipped", "refused", "notrun", "unknown-pass"} {
			idxs := []int{}
			for i := 1; i < len(ls); i++ {
				if omittable(ls[i]) && tokenKind(ls[i]) == kind {
					idxs = append(idxs, i)
				}
			}
			if len(idxs) > 1 {
				drop := idxs[len(idxs)-1]
				return append(ls[:drop], ls[drop+1:]...), kind, true
			}
		}
		return ls, "", false
	}
	for over(lines) {
		next, kind, ok := omitOne(lines)
		if !ok {
			break
		}
		lines = next
		omittedKinds[kind]++
		omittedTotal++
	}
	// pack merges the operator lines carrying prefix into one line, keeping every other
	// line in place (an operator line interleaved between two same-prefix lines stays) and
	// never cutting an item's id prefix — only each item's summary is shortened.
	pack := func(prefix string) bool {
		idxs := []int{}
		for i := 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], prefix) && !isPackedOperator(lines[i]) {
				idxs = append(idxs, i)
			}
		}
		if len(idxs) < 2 {
			return false
		}
		items := make([]string, 0, len(idxs))
		for _, i := range idxs {
			items = append(items, lines[i])
		}
		build := func(summaryLimit int) []string {
			parts := make([]string, len(items))
			for k, it := range items {
				pre, sum := splitOperatorLine(it)
				if summaryLimit >= 0 {
					sum = truncateRunes(sum, summaryLimit)
				}
				parts[k] = pre + sum
			}
			merged := strings.Join(parts, " · ")
			drop := map[int]bool{}
			for _, i := range idxs {
				drop[i] = true
			}
			out := make([]string, 0, len(lines)-len(idxs)+1)
			for i, line := range lines {
				if i == idxs[0] {
					out = append(out, merged)
					continue
				}
				if drop[i] {
					continue
				}
				out = append(out, line)
			}
			return out
		}
		for _, limit := range []int{-1, 120, 80, 40, 20, 10, 4, 0} {
			cand := build(limit)
			if !over(cand) || limit == 0 {
				lines = cand
				return true
			}
		}
		return true
	}
	for over(lines) {
		if !pack("card: ") && !pack("uncarded: ") {
			break
		}
	}
	for _, limit := range []int{120, 80, 40, 20} {
		if !over(lines) {
			break
		}
		shortenNonOperator(limit)
	}
	for _, limit := range []int{120, 80, 40, 20} {
		if !over(lines) {
			break
		}
		shortenOperator(limit)
	}
	fits := !over(lines)
	if fits {
		if note := truncationNote(shortened, omittedKinds, omittedTotal); note != "" {
			cand := append(append([]string(nil), lines...), note)
			for over(cand) {
				next, kind, ok := omitOne(cand[:len(cand)-1])
				if !ok {
					break
				}
				cand = append(next, cand[len(cand)-1])
				omittedKinds[kind]++
				omittedTotal++
				cand[len(cand)-1] = truncationNote(shortened, omittedKinds, omittedTotal)
			}
			if over(cand) {
				fits = false
			} else {
				lines = cand
			}
		}
	}
	if !fits {
		lines = append(lines, overflowPrefix+" — see "+renderPathOf(lines))
	}
	return strings.Join(lines, "\n") + "\n", fits
}

// splitOperatorLine splits an operator item line into its id-bearing prefix (through the
// ` — ` separator) and its summary. The prefix is never shortened.
func splitOperatorLine(line string) (prefix, summary string) {
	if i := strings.Index(line, " — "); i >= 0 {
		return line[:i+len(" — ")], line[i+len(" — "):]
	}
	return line, ""
}

// shortenOperatorLine shortens an operator item line to limit runes by cutting only its
// summary — the `card: <card id> <ledger id> — ` / `uncarded: <ledger id> — ` prefix is
// always kept whole.
func shortenOperatorLine(line string, limit int) string {
	if len([]rune(line)) <= limit {
		return line
	}
	prefix, summary := splitOperatorLine(line)
	budget := limit - len([]rune(prefix))
	if budget < 1 {
		return prefix
	}
	return prefix + truncateRunes(summary, budget)
}

// truncationNote names how many lines were shortened and how many of which token kinds
// were omitted to fit.
func truncationNote(shortened int, omittedKinds map[string]int, omittedTotal int) string {
	parts := []string{}
	if shortened > 0 {
		parts = append(parts, fmt.Sprintf("%d shortened", shortened))
	}
	if omittedTotal > 0 {
		kinds := []string{}
		for _, kind := range []string{"debt", "skipped", "refused", "notrun", "unknown-pass"} {
			if n := omittedKinds[kind]; n > 0 {
				kinds = append(kinds, fmt.Sprintf("%d %s", n, kind))
			}
		}
		parts = append(parts, strings.Join(kinds, ", ")+" omitted")
	}
	if len(parts) == 0 {
		return ""
	}
	return "truncated: " + strings.Join(parts, " · ") + " to fit"
}

// renderPathOf returns the render path named in the screen's header line.
func renderPathOf(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	if i := strings.Index(lines[0], "render: "); i >= 0 {
		return lines[0][i+len("render: "):]
	}
	return lines[0]
}

// AppendTail appends the tail's verdict lines from tailOutput (the manager-receipt --check
// / --debt output) to both the screen and the render, skipping a line already present
// verbatim, so the archive stays complete and the SC4 token counts stay equal.
func AppendTail(screen, render, tailOutput string) (string, string) {
	added := []string{}
	for _, raw := range strings.Split(tailOutput, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !isTailVerdictLine(line) {
			continue
		}
		if !hasLine(render, line) {
			render = appendLine(render, line)
		}
		if !hasLine(screen, line) {
			added = append(added, line)
		}
	}
	if len(added) == 0 {
		return screen, render
	}
	var lines []string
	if strings.TrimSpace(screen) != "" {
		lines = strings.Split(strings.TrimRight(screen, "\n"), "\n")
	}
	lines = append(lines, added...)
	screen, _ = fit(lines)
	return screen, render
}

// isTailVerdictLine reports whether a tail-output line is one of manager-receipt's verdict
// lines or a debt/skip line AppendTail preserves.
func isTailVerdictLine(line string) bool {
	for _, prefix := range tailSentinels {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func hasLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

func appendLine(text, line string) string {
	if text == "" {
		return line + "\n"
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + line + "\n"
}
