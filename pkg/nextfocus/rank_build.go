// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// ObjectiveOf returns the objective names a candidate traces to: a goal names its
// objective directly; a task or topic reaches it through its `goals`. A set, because a
// row may serve more than one objective.
func ObjectiveOf(board *RankBoard, kind, name string) map[string]bool {
	out := map[string]bool{}
	page := board.read(name)
	if page.kind == "" {
		return out
	}
	if kind == "goal" {
		addObjectiveLinks(out, page.row)
		return out
	}
	for _, goal := range wikilinksOf(page.row.Goals) {
		goalPage := board.read(goal)
		if goalPage.kind == "" {
			continue
		}
		addObjectiveLinks(out, goalPage.row)
	}
	return out
}

func addObjectiveLinks(out map[string]bool, row pkg.VaultAPIRow) {
	for _, name := range wikilinksOf(row.Objective) {
		out[name] = true
	}
	for _, name := range wikilinksOf(row.Objectives) {
		out[name] = true
	}
}

// wikilinksOf extracts the `[[target]]` names from a row's raw entry list.
func wikilinksOf(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, wikilinks(entry)...)
	}
	return out
}

// ReadStatedShares returns the objectives carrying a parseable `stated_share`, in
// sorted-name order. An objective with no `stated_share` is absent, not zero.
func ReadStatedShares(board *RankBoard) []statedShare {
	out := make([]statedShare, 0)
	for _, row := range board.rows.ofKind("objective") {
		value, ok := ParseShare(row.StatedShare)
		if !ok {
			continue
		}
		out = append(out, statedShare{Name: row.Title, Value: value})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ObjectiveDeficits returns ([{name, stated, actual, deficit}] ranked by deficit desc,
// state). Only objectives that BOTH state a share and trace at least one page are
// ranked; an objective with a share but no finished work this week reads actual 0.0.
func ObjectiveDeficits(ctx context.Context, board *RankBoard, vault string, day time.Time) ([]RankDeficit, string) {
	stated := ReadStatedShares(board)
	if len(stated) == 0 {
		return []RankDeficit{}, "no-stated-shares"
	}
	actual, state := ReadActualShares(ctx, vault, day)
	if actual == nil {
		return []RankDeficit{}, state
	}
	rows := make([]RankDeficit, 0, len(stated))
	for _, share := range stated {
		actualShare := actual[share.Name]
		rows = append(rows, RankDeficit{
			Name: share.Name, Stated: share.Value,
			Actual: actualShare, Deficit: share.Value - actualShare,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Deficit > rows[j].Deficit })
	return rows, "ok"
}

// DueToday returns tasks deferred or flagged for day — the highest rank there is.
func DueToday(ctx context.Context, board *RankBoard, day, moment time.Time, stderr io.Writer) []RankCandidate {
	iso := day.Format("2006-01-02")
	out := make([]RankCandidate, 0)
	for _, row := range board.rows.ofKind("task") {
		candidate, ok := dueTodayRow(ctx, board, row, iso, moment, stderr)
		if ok {
			out = append(out, candidate)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func dueTodayRow(ctx context.Context, board *RankBoard, row pkg.VaultAPIRow, iso string, moment time.Time, stderr io.Writer) (RankCandidate, bool) {
	if terminalStatuses[row.Status] {
		return RankCandidate{}, false
	}
	deferState, _, deferErr := pkg.DeferState(ctx, row.DeferDateRaw, moment)
	if row.DeferDateInvalid {
		deferState = pkg.DeferInvalid
	}
	if deferState == pkg.DeferInvalid {
		_, _ = fmt.Fprintf(stderr, "next-focus: %v — treating as deferred\n", deferErr)
	}
	deferDisplay := pkg.Display(ctx, row.DeferDateRaw)
	dueD := ""
	if row.DueDate != nil {
		dueD = *row.DueDate
	}
	if len(dueD) > 10 {
		dueD = dueD[:10]
	}
	parked := deferState == pkg.DeferDeferred || deferState == pkg.DeferInvalid
	overdue := dueD != "" && dueD <= iso
	active := deferState == pkg.DeferDue
	due := !parked && (overdue || active)
	flagged := row.FlagYAML && row.FlagSetBy == "operator"
	if !(due || flagged) {
		return RankCandidate{}, false
	}
	why := dueTodayWhy(overdue, due, dueD, iso, deferDisplay)
	return Candidate(row.Title, "task", row,
		RankSource{Period: "due-today", File: filepath.Join(board.Vault, row.Path), Line: 1}, why), true
}

func dueTodayWhy(overdue, due bool, dueD, iso, deferDisplay string) string {
	switch {
	case overdue && dueD < iso:
		return "overdue since " + dueD
	case due && (dueD == iso || deferDisplay == iso):
		return "due today"
	case due:
		return "active since " + deferDisplay
	default:
		return "operator-flagged"
	}
}

// PlanCandidates walks the four tiers in rank order, returning the candidates and the
// deferred page keys.
func PlanCandidates(ctx context.Context, vault string, board *RankBoard, day time.Time, notes *[]string) ([]RankCandidate, map[pageKey]bool) {
	_ = ctx
	keys := PeriodKeys(day)
	tiers := []struct {
		period string
		parse  func(string) []planItem
	}{
		{"weekly", parseWeeklyItems},
		{"monthly", ParseMonthly},
		{"quarterly", ParseQuarterly},
		{"yearly", ParseYearly},
	}
	out := make([]RankCandidate, 0)
	weeklyText := ""
	haveWeekly := false
	for _, tier := range tiers {
		path := PlanPath(vault, tier.period, keys[tier.period])
		text, reason := readTextUTF8(path)
		if reason != "" {
			*notes = append(*notes, fmt.Sprintf("%s %s: %s", tier.period, keys[tier.period], reason))
			continue
		}
		if tier.period == "weekly" {
			weeklyText, haveWeekly = text, true
		}
		items := tier.parse(text)
		if len(items) == 0 {
			*notes = append(*notes, fmt.Sprintf("%s %s: no parseable items", tier.period, keys[tier.period]))
		}
		for _, item := range items {
			for _, name := range item.Names {
				page := board.read(name)
				if page.kind == "" {
					*notes = append(*notes, fmt.Sprintf("%s: no page in tasks/goals/topics", name))
					continue
				}
				out = append(out, Candidate(name, page.kind, page.row,
					RankSource{Period: tier.period, File: path, Line: item.Line}, item.Title))
			}
		}
	}
	deferred := map[pageKey]bool{}
	if haveWeekly {
		collectDeferred(board, weeklyText, keys["weekly"], deferred, notes)
	}
	return out, deferred
}

func collectDeferred(board *RankBoard, weeklyText, weeklyKey string, deferred map[pageKey]bool, notes *[]string) {
	names, headingLine, present := ParseDeferred(weeklyText)
	if !present {
		return
	}
	for _, entry := range names {
		kind, path := board.ResolvePage(entry.Name)
		if path == "" {
			*notes = append(*notes, fmt.Sprintf("deferred %s: no page in tasks/goals/topics", entry.Name))
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(path), ".md")
		deferred[pageKey{kind: kind, name: stem}] = true
	}
	*notes = append(*notes, fmt.Sprintf("weekly %s: # Explicitly Deferred (line %d) — %d name(s) excluded",
		weeklyKey, headingLine, len(deferred)))
}

// Proposed returns the important items in NO current plan — at most PROPOSAL_CAP, one
// card each — plus the rows withheld by the per-objective cap.
func Proposed(ctx context.Context, vault string, board *RankBoard, planned map[pageKey]bool, alertsState string, alertsLines []string, dismissedKeys map[string]bool, capPerObjective *int) ([]RankCandidate, []RankCandidate) {
	_ = ctx
	rows := make([]RankCandidate, 0)
	if alertsState == "firing" {
		name := "prod alert firing"
		if len(alertsLines) > 0 {
			name = alertsLines[0]
		}
		rows = append(rows, RankCandidate{
			Kind: "alert", Name: name,
			Source: RankSource{Period: "unplanned", File: "prometheus-alerts.sh", Line: 1},
			Why:    "alert firing, in no current plan",
			Action: "add to this week's plan",
		})
	}
	rows = append(rows, p1Rows(board, planned)...)
	rows = append(rows, blockedGoalRows(board, planned)...)
	kept := make([]RankCandidate, 0)
	for _, row := range rows {
		row.CardKey = CardKey(vault, row.Kind, row.Name)
		if dismissedKeys[row.CardKey] {
			continue
		}
		row.Payload = shlexQuotePayload(row)
		kept = append(kept, row)
	}
	if capPerObjective == nil {
		return kept, []RankCandidate{}
	}
	return capProposals(board, kept, *capPerObjective)
}

func shlexQuotePayload(row RankCandidate) string {
	return openqueue.ShlexQuote(fmt.Sprintf("%s — %s — %s:%d",
		row.Name, row.Why, row.Source.File, row.Source.Line))
}

func p1Rows(board *RankBoard, planned map[pageKey]bool) []RankCandidate {
	out := make([]RankCandidate, 0)
	for _, row := range board.rows.ofKind("task") {
		if row.Priority != 1 || terminalStatuses[row.Status] {
			continue
		}
		if planned[pageKey{"task", row.Title}] {
			continue
		}
		out = append(out, Candidate(row.Title, "task", row,
			RankSource{Period: "unplanned", File: filepath.Join(board.Vault, row.Path), Line: 1},
			"priority: 1, in no current plan"))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func blockedGoalRows(board *RankBoard, planned map[pageKey]bool) []RankCandidate {
	out := make([]RankCandidate, 0)
	for _, row := range board.rows.ofKind("goal") {
		blocked := blockedByText(row)
		if row.Status != "hold" || blocked == "" {
			continue
		}
		if planned[pageKey{"goal", row.Title}] {
			continue
		}
		out = append(out, Candidate(row.Title, "goal", row,
			RankSource{Period: "unplanned", File: filepath.Join(board.Vault, row.Path), Line: 1},
			fmt.Sprintf("blocked on %s, in no current plan", blocked)))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// blockedByText is the row's `blocked_by` as the old frontmatter reader rendered it:
// a list joined with ", ", or the scalar's raw text.
func blockedByText(row pkg.VaultAPIRow) string {
	if len(row.BlockedBy) > 0 {
		return strings.Join(row.BlockedBy, ", ")
	}
	return row.BlockedByRaw
}

func capProposals(board *RankBoard, kept []RankCandidate, capPerObjective int) ([]RankCandidate, []RankCandidate) {
	counts := map[string]int{}
	capped := make([]RankCandidate, 0, len(kept))
	withheld := make([]RankCandidate, 0)
	for _, row := range kept {
		objectives := ObjectiveOf(board, row.Kind, row.Name)
		if len(objectives) == 0 {
			capped = append(capped, row)
			continue
		}
		key := sortKeys(objectives)[0]
		if counts[key] < capPerObjective {
			counts[key]++
			capped = append(capped, row)
			continue
		}
		row.WithheldBy = key
		withheld = append(withheld, row)
	}
	return capped, withheld
}

// Build runs the whole reading: capacity, alerts, dismissals, due-today, the four plan
// tiers, the reserved slot, proposals and the render. Every task, goal, objective and
// topic row comes from the vault-api client; only the plan notes, the alerts script
// and the task-lineage script are read from the vault tree.
func Build(ctx context.Context, vault, tasksDir string, day time.Time, live, target *int, plugin, alertsScript string, moment time.Time, stateDir string, client pkg.VaultAPIClient, stderr io.Writer) (*RankResult, error) {
	rows, err := newRowSource(ctx, client, vault)
	if err != nil {
		return nil, err
	}
	board := newRankBoard(vault, tasksDir, rows)
	notes := make([]string, 0)
	live, target, capacitySource := ReadCapacity(ctx, live, target, plugin)
	alertsState, alertsLines := ReadAlerts(ctx, vault, alertsScript)
	dismissals, dismissNotes := LoadDismissals(stateDir)
	notes = append(notes, dismissNotes...)
	dismissedKeys := map[string]bool{}
	for _, record := range dismissals {
		dismissedKeys[fmt.Sprint(record["card_key"])] = true
	}
	today := DueToday(ctx, board, day, moment, stderr)
	planned, deferredKeys := PlanCandidates(ctx, vault, board, day, &notes)
	ordered := dedupeRanked(append(today, planned...))
	deficits, deficitState := ObjectiveDeficits(ctx, board, vault, day)
	emitted, reservedMeta, reservedIndex := selectEmitted(board, ordered, deficits, deficitState, &notes)
	plannedKeys := map[pageKey]bool{}
	for _, row := range ordered {
		plannedKeys[pageKey{row.Kind, row.Name}] = true
	}
	for key := range deferredKeys {
		plannedKeys[key] = true
	}
	capPerObjective := CapPerObjective
	proposedRows, proposedWithheld := Proposed(ctx, vault, board,
		plannedKeys, alertsState, alertsLines, dismissedKeys, &capPerObjective)
	proposedRows, addedRows := autoAddPlanGaps(ctx, vault, tasksDir, day, proposedRows, client, &notes)
	proposed, proposedOverflow := splitProposals(proposedRows)
	result := &RankResult{
		AsOf:              day.Format("2006-01-02"),
		Capacity:          RankCapacity{Live: live, Target: target, Source: capacitySource, BelowCap: belowCap(live, target)},
		Alerts:            alertsState,
		ObjectiveDeficits: deficits,
		DeficitState:      deficitState,
		ReservedSlot:      reservedMeta,
		ReservedRow:       reservedRowName(emitted, reservedIndex),
		Candidates:        emitted,
		Overflow:          overflowNames(ordered, emitted),
		Added:             addedRows,
		Proposed:          proposed,
		ProposedOverflow:  proposedOverflow,
		ProposedWithheld:  candidateNames(proposedWithheld),
		Dismissed:         dismissals,
		Notes:             dedupeStrings(notes),
	}
	result.Render = RenderRank(result)
	return result, nil
}

func belowCap(live, target *int) bool {
	return live != nil && target != nil && (*target == 0 || *live < *target)
}

// autoAddPlanGaps applies the operator's 2026-12-30 ruling ("add automatically",
// card eee6a5f4d79cbec7df883ad7f4b694a1) to the plan-gap proposals about
// priority: 1 tasks: the script writes each such task into the weekly plan itself
// and reports it under `Added to this week's plan:` — no card is raised. The
// firing-alert and blocked-goal proposals of the same script are not covered by
// the ruling and keep their cards. A row whose plan write is refused (unreadable
// weekly note, no page for the name) is reported as a note only and never stays
// in `proposed[]`, so the card path cannot post a question the ruling already
// answered.
func autoAddPlanGaps(
	ctx context.Context,
	vault, tasksDir string,
	day time.Time,
	rows []RankCandidate,
	client pkg.VaultAPIClient,
	notes *[]string,
) ([]RankCandidate, []RankCandidate) {
	_ = ctx
	state := vaultAPIPageState(client)
	remaining := make([]RankCandidate, 0, len(rows))
	added := make([]RankCandidate, 0)
	for _, row := range rows {
		if row.Kind != "task" || row.Why != "priority: 1, in no current plan" {
			remaining = append(remaining, row)
			continue
		}
		if _, _, err := AddToPlan(vault, tasksDir, row.Name, day, row.Why, state, true); err != nil {
			*notes = append(*notes, fmt.Sprintf("auto-add %s: %v — not proposed (no card)", row.Name, err))
			continue
		}
		added = append(added, row)
	}
	return remaining, added
}

func dedupeRanked(rows []RankCandidate) []RankCandidate {
	seen := map[pageKey]bool{}
	ordered := make([]RankCandidate, 0, len(rows))
	for _, row := range rows {
		key := pageKey{kind: row.Kind, name: row.Name}
		if seen[key] {
			continue
		}
		seen[key] = true
		ordered = append(ordered, row)
	}
	return ordered
}

// selectEmitted applies the reserved slot and the CAP, returning the emitted rows,
// the reserved objective (nil when none) and the reserved row's index in emitted (-1
// when none).
func selectEmitted(board *RankBoard, ordered []RankCandidate, deficits []RankDeficit, deficitState string, notes *[]string) ([]RankCandidate, *RankDeficit, int) {
	reservedIndex := -1
	var reservedMeta *RankDeficit
	if deficitState == "ok" && len(deficits) > 0 && deficits[0].Deficit > 0 {
		below := deficits[0]
		for i := range ordered {
			if ordered[i].Source.Period == "due-today" {
				continue
			}
			if ObjectiveOf(board, ordered[i].Kind, ordered[i].Name)[below.Name] {
				reservedIndex = i
				meta := below
				reservedMeta = &meta
				break
			}
		}
		if reservedIndex < 0 {
			*notes = append(*notes, fmt.Sprintf(
				"reserved slot: %s is furthest below (%.1f%%) but no plan-tier candidate traces to it",
				below.Name, below.Deficit))
		}
	}
	emitted := make([]RankCandidate, 0, RankCap)
	if reservedIndex >= 0 {
		ordered[reservedIndex].Reserved = true
		emitted = append(emitted, ordered[reservedIndex])
		for i := range ordered {
			if i == reservedIndex || len(emitted) >= RankCap {
				continue
			}
			emitted = append(emitted, ordered[i])
		}
		reservedIndex = 0
	} else {
		for i := range ordered {
			if len(emitted) >= RankCap {
				break
			}
			emitted = append(emitted, ordered[i])
		}
	}
	for i := range emitted {
		emitted[i].Rank = i + 1
	}
	return emitted, reservedMeta, reservedIndex
}

func reservedRowName(emitted []RankCandidate, reservedIndex int) *string {
	if reservedIndex < 0 || reservedIndex >= len(emitted) {
		return nil
	}
	name := emitted[reservedIndex].Name
	return &name
}

func overflowNames(ordered, emitted []RankCandidate) []string {
	emittedSet := map[pageKey]bool{}
	for _, row := range emitted {
		emittedSet[pageKey{row.Kind, row.Name}] = true
	}
	out := make([]string, 0)
	for _, row := range ordered {
		if !emittedSet[pageKey{row.Kind, row.Name}] {
			out = append(out, row.Name)
		}
	}
	return out
}

func splitProposals(rows []RankCandidate) ([]RankCandidate, []string) {
	proposed := rows
	if len(proposed) > ProposalCap {
		proposed = proposed[:ProposalCap]
	}
	overflow := make([]string, 0)
	if len(rows) > ProposalCap {
		for _, row := range rows[ProposalCap:] {
			overflow = append(overflow, row.Name)
		}
	}
	return proposed, overflow
}

func candidateNames(rows []RankCandidate) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Name)
	}
	return out
}
