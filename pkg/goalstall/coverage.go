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

	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

// Criterion is one open criterion's entry: label, evidence rating, quoted value.
type Criterion struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Rating Rating `json:"rating"`
	Value  string `json:"value,omitempty"`
}

// ProbeInvalid names an open criterion whose probe could not run.
type ProbeInvalid struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

var (
	// boxLine mirrors goalclosureread's boxPattern: only `x`/`X` closes a box.
	boxLine      = regexp.MustCompile(`^[ \t]*[-*+][ \t]*\[(.)\][ \t]*(.*)$`)
	criterionID  = regexp.MustCompile(`^((?:SC|DoD)\d+)\b`)
	checkboxLead = regexp.MustCompile(`^\s*[-*+]\s*\[(.)\]\s*`)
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

// BuildCriteria maps every open closure box to its coverage row's evidence
// rating and quoted value; a box with no row is an incomplete-coverage error.
func BuildCriteria(ctx context.Context, goalPage, coverageRows string) ([]Criterion, error) {
	boxes, err := openBoxes(ctx, goalPage)
	if err != nil {
		return nil, err
	}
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

// matchRows pairs each box with one consumed row: token or exact label match
// first across every box, then a long-enough prefix fallback.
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

// openBoxes returns the open boxes of the two closure sections, labelled SCn /
// DoDn. Fences are stripped via goalclosureread; an absent section is skipped
// (a goal page whose DoD was removed still has measurable SC criteria), while a
// page with neither section or an empty one is refused — never "no open criteria".
func openBoxes(ctx context.Context, page string) ([]openBox, error) {
	stripped, ok := goalclosureread.StripFences(goalclosureread.Normalise(page))
	if !ok {
		return nil, errors.Errorf(ctx, "goal page has an unclosed code fence")
	}
	var boxes []openBox
	seen := 0
	for _, section := range []struct{ heading, prefix string }{
		{"# Success Criteria", "SC"},
		{"# Definition of Done", "DoD"},
	} {
		candidates, found := sectionBoxes(stripped, section.heading)
		if !found {
			continue
		}
		seen++
		if len(candidates) == 0 {
			return nil, errors.Errorf(ctx, "%s carries no closure box", section.heading)
		}
		for _, candidate := range candidates {
			if candidate.open {
				boxes = append(boxes, openBox{
					id:    boxID(candidate.label, section.prefix, candidate.position),
					label: candidate.label,
				})
			}
		}
	}
	if seen == 0 {
		return nil, errors.Errorf(ctx, "goal page has no # Success Criteria or # Definition of Done section")
	}
	return boxes, nil
}

// sectionBoxes returns every closure box under one heading, with its position.
func sectionBoxes(page, heading string) ([]sectionBox, bool) {
	var boxes []sectionBox
	inSection, found := false, false
	for _, line := range strings.Split(page, "\n") {
		if strings.HasPrefix(line, "# ") {
			inSection = strings.TrimSpace(line) == heading
			found = found || inSection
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
			label: strings.TrimSpace(match[2]), open: match[1] != "x" && match[1] != "X",
			position: len(boxes) + 1,
		})
	}
	return boxes, found
}

// boxID uses the box's own SCn / DoDn label, else its position in the section.
func boxID(label, prefix string, position int) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(label), "*` ")
	if match := criterionID.FindStringSubmatch(trimmed); match != nil {
		return match[1]
	}
	return fmt.Sprintf("%s%d", prefix, position)
}

// parseRows parses `box | driving | evidence | proposal`; evidence joins the
// middle cells so a ` | ` in a command survives.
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

// matchRow finds one unused row: token or exact label, or with prefix=true a
// normalized prefix at least minPrefixRunes long on both sides.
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

// parseEvidence reads `measured(<value>)`, `probe-invalid(<error>)`, `asserted`, `none`.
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
