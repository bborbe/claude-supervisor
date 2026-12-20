// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// Criterion is one open criterion's entry in the round's outcome measurement:
// its label, its evidence rating and the quoted measured value behind it.
type Criterion struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Rating Rating `json:"rating"`
	Value  string `json:"value,omitempty"`
}

// ProbeInvalid names an open criterion whose probe could not run, with the
// probe's own error quoted.
type ProbeInvalid struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

var (
	boxLine      = regexp.MustCompile(`^\s*[-*]\s*\[([ xX/])\]\s*(.+?)\s*$`)
	criterionID  = regexp.MustCompile(`^((?:SC|DoD)\d+)\b`)
	checkboxLead = regexp.MustCompile(`^\s*[-*]\s*\[[ xX/]\]\s*`)
)

// openBox is one open closure box of a goal page.
type openBox struct {
	id    string
	label string
}

// coverageRow is one parsed row of the coverage agent's return.
type coverageRow struct {
	box      string
	evidence string
}

// minPrefixRunes is the shortest normalized label a prefix fallback may match.
const minPrefixRunes = 15

// BuildCriteria maps every open closure box of the goal page to its coverage
// row's evidence rating and quoted value. An open box with no matching row is
// an error: the coverage run was incomplete, not shorter.
func BuildCriteria(ctx context.Context, goalPage, coverageRows string) ([]Criterion, error) {
	boxes := openBoxes(goalPage)
	if len(boxes) == 0 {
		return nil, nil
	}
	rows := parseRows(coverageRows)
	matches := matchRows(boxes, rows)
	criteria := make([]Criterion, 0, len(boxes))
	for i, box := range boxes {
		if matches[i] < 0 {
			return nil, errors.Errorf(ctx,
				"incomplete coverage: open criterion %s has no coverage row", box.id)
		}
		evidence := rows[matches[i]].evidence
		rating, value, ok := parseEvidence(evidence)
		if !ok {
			return nil, errors.Errorf(ctx,
				"criterion %s: unrecognized or empty evidence rating %q", box.id, evidence)
		}
		criteria = append(criteria, Criterion{
			ID: box.id, Label: box.label, Rating: rating, Value: value,
		})
	}
	return criteria, nil
}

// matchRows pairs each open box with one coverage row: token or exact label
// matches first across every box, then a long-enough normalized prefix match
// for the boxes still unmatched. A row is consumed once.
func matchRows(boxes []openBox, rows []coverageRow) []int {
	matches := make([]int, len(boxes))
	for i := range matches {
		matches[i] = -1
	}
	used := make([]bool, len(rows))
	for i, box := range boxes {
		if index, found := matchRow(box, rows, used, false); found {
			matches[i], used[index] = index, true
		}
	}
	for i, box := range boxes {
		if matches[i] >= 0 {
			continue
		}
		if index, found := matchRow(box, rows, used, true); found {
			matches[i], used[index] = index, true
		}
	}
	return matches
}

// sectionBox is one closure checkbox under a section heading.
type sectionBox struct {
	label    string
	open     bool
	position int
}

// openBoxes returns the open boxes (`[ ]` or `[/]`) of the two closure
// sections, in page order, labelled SCn / DoDn.
func openBoxes(page string) []openBox {
	var boxes []openBox
	for _, section := range []struct{ heading, prefix string }{
		{"# Success Criteria", "SC"},
		{"# Definition of Done", "DoD"},
	} {
		for _, candidate := range sectionBoxes(page, section.heading) {
			if !candidate.open {
				continue
			}
			boxes = append(boxes, openBox{
				id:    boxID(candidate.label, section.prefix, candidate.position),
				label: candidate.label,
			})
		}
	}
	return boxes
}

// sectionBoxes returns every closure checkbox under one top-level heading with
// its position among all boxes of that section — closed boxes included, so a
// positional id matches the box's own place on the page.
func sectionBoxes(page, heading string) []sectionBox {
	var boxes []sectionBox
	inSection := false
	for _, line := range strings.Split(page, "\n") {
		if strings.HasPrefix(line, "# ") {
			inSection = strings.TrimSpace(line) == heading
			continue
		}
		if !inSection {
			continue
		}
		match := boxLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		boxes = append(boxes, sectionBox{
			label:    strings.TrimSpace(match[2]),
			open:     match[1] == " " || match[1] == "/",
			position: len(boxes) + 1,
		})
	}
	return boxes
}

// boxID uses the box's own SCn / DoDn label when it carries one, else its
// position within its section.
func boxID(label, prefix string, position int) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(label), "*` ")
	if match := criterionID.FindStringSubmatch(trimmed); match != nil {
		return match[1]
	}
	return fmt.Sprintf("%s%d", prefix, position)
}

// parseRows parses the coverage agent's rows: one per box, cells separated by
// ` | ` — box, driving item, evidence, proposal. The evidence cell is the join
// of the middle cells, so a ` | ` inside a probe command does not split it.
func parseRows(text string) []coverageRow {
	var rows []coverageRow
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.Trim(strings.TrimSpace(line), "|")
		cells := strings.Split(trimmed, " | ")
		if len(cells) < 4 {
			continue
		}
		evidence := strings.Trim(strings.TrimSpace(
			strings.Join(cells[2:len(cells)-1], " | ")), "`")
		rows = append(rows, coverageRow{
			box: strings.TrimSpace(cells[0]), evidence: evidence,
		})
	}
	return rows
}

// matchRow finds one unused coverage row for one open box: by its SCn/DoDn
// token or exact normalized label, or — when prefix is true — by a normalized
// prefix at least minPrefixRunes long on both sides.
func matchRow(box openBox, rows []coverageRow, used []bool, prefix bool) (int, bool) {
	for i, row := range rows {
		if used[i] {
			continue
		}
		if rowMatchesBox(row.box, box, prefix) {
			return i, true
		}
	}
	return 0, false
}

func rowMatchesBox(rowBox string, box openBox, prefix bool) bool {
	cleaned := strings.TrimSpace(strings.TrimLeft(
		checkboxLead.ReplaceAllString(rowBox, ""), "*` "))
	if match := criterionID.FindStringSubmatch(cleaned); match != nil {
		return strings.EqualFold(match[1], box.id)
	}
	norm := normalizeSpace(strings.ToLower(cleaned))
	labelNorm := normalizeSpace(strings.ToLower(box.label))
	if norm == "" || labelNorm == "" {
		return false
	}
	if !prefix {
		return norm == labelNorm
	}
	if len([]rune(norm)) < minPrefixRunes || len([]rune(labelNorm)) < minPrefixRunes {
		return false
	}
	return strings.HasPrefix(labelNorm, norm) || strings.HasPrefix(norm, labelNorm)
}

func normalizeSpace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// parseEvidence reads the evidence cell: `measured(<value>)`,
// `probe-invalid(<error>)`, `asserted` or `none`.
func parseEvidence(cell string) (Rating, string, bool) {
	trimmed := strings.TrimSpace(strings.Trim(cell, "`"))
	lower := strings.ToLower(trimmed)
	for _, named := range []struct {
		prefix string
		rating Rating
	}{
		{"measured(", RatingMeasured},
		{"probe-invalid(", RatingProbeInvalid},
	} {
		if strings.HasPrefix(lower, named.prefix) && strings.HasSuffix(trimmed, ")") {
			inner := strings.TrimSpace(trimmed[len(named.prefix) : len(trimmed)-1])
			if inner == "" {
				return "", "", false
			}
			return named.rating, inner, true
		}
	}
	asserted := strings.ToLower(string(RatingAsserted))
	none := strings.ToLower(string(RatingNone))
	switch {
	case lower == asserted || strings.HasPrefix(lower, asserted+" "):
		return RatingAsserted, "", true
	case lower == none || strings.HasPrefix(lower, none+" "):
		return RatingNone, "", true
	}
	return "", "", false
}

// Digest is the sha256 of the canonical JSON of the criteria sorted by id.
func Digest(criteria []Criterion) string {
	sorted := append([]Criterion(nil), criteria...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	body, _ := json.Marshal(sorted)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// probeInvalid collects the open criteria whose probe could not run.
func probeInvalid(criteria []Criterion) []ProbeInvalid {
	var out []ProbeInvalid
	for _, criterion := range criteria {
		if criterion.Rating == RatingProbeInvalid {
			out = append(out, ProbeInvalid{ID: criterion.ID, Error: criterion.Value})
		}
	}
	return out
}
