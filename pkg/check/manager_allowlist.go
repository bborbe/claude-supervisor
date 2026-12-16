// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The manager allowlist check asserts that docs/permission-allowlist.md and
// server/manager-allowlist.json still describe the same list. Two artifacts, one policy: the JSON
// is what the server matches against, the doc is what a human reads. Without this check they drift
// the moment someone edits one — and the drift is silent in the worst direction, because the doc is
// the thing a reader trusts and the JSON is the thing that actually decides.
//
// ⚠️ IT COMPARES THE WHOLE ENTRY, NOT THE PREFIX. A prefix-only comparison cannot see a `tool`
// change, a dropped `confine`, or an entry demoted from `exact` to a bare prefix. Each entry is
// therefore keyed on its prefix and compared as a (tool, exact, confine) signature.
//
// A prefix present in one artifact and not the other is a failure in both directions: in the JSON
// only means the system allows something the doc never describes; in the doc only means the doc
// promises something the system will not do. A duplicate prefix in either artifact is also a
// failure — with two entries on one prefix, "which one matched" is undecidable.
//
// The operator-only class is checked the same way: the doc's `| Form |` table must name exactly the
// forms the shared fixture exercises. A form documented but untested is a promise nothing checks; a
// form tested but undocumented is a gate the operator cannot read about.
const (
	managerAllowlistDocRel     = "docs/permission-allowlist.md"
	managerAllowlistJSONRel    = "server/manager-allowlist.json"
	managerAllowlistFixtureRel = "server/permission-tier.fixtures.json"
)

var (
	managerAllowlistToolHeaderRe = regexp.MustCompile(`^\|\s*Tool\s*\|\s*Prefix\s*\|`)
	managerAllowlistFormHeaderRe = regexp.MustCompile(`^\|\s*Form\s*\|`)
	managerAllowlistFormCellRe   = regexp.MustCompile("^`([^`]+)`$")
)

// managerAllowlistEntry is one parsed entry: the doc row or the JSON entry, reduced to the
// signature both artifacts must agree on.
type managerAllowlistEntry struct {
	tool    string
	exact   bool
	confine string
}

// runManagerAllowlist is the Go port of the manager-allowlist check: the doc and the JSON
// describe the same entries (tool, exact, confine), and the doc's operator-only forms equal the
// fixture's forms.
func runManagerAllowlist(root string, _ []string, stdout, stderr io.Writer) int {
	docPath := filepath.Join(root, managerAllowlistDocRel)
	jsonPath := filepath.Join(root, managerAllowlistJSONRel)
	fixturePath := filepath.Join(root, managerAllowlistFixtureRel)

	docData, err := os.ReadFile(docPath)
	if err != nil {
		return managerAllowlistDie(stderr,
			"%s is unreadable (%v) — the allowlist has no human-readable half.", docPath, err)
	}
	lines := strings.Split(string(docData), "\n")

	docEntries, docOrder, fail := managerAllowlistDocEntries(lines, docPath, stderr)
	if fail {
		return 1
	}
	jsonEntries, jsonOrder, fail := managerAllowlistJSONEntries(jsonPath, stderr)
	if fail {
		return 1
	}

	onlyJSON := managerAllowlistOnly(jsonOrder, docEntries)
	if len(onlyJSON) > 0 {
		return managerAllowlistDie(stderr,
			"in %s but not documented: %s — the system would allow an entry the doc never describes.",
			jsonPath, strings.Join(onlyJSON, ", "))
	}
	onlyDoc := managerAllowlistOnly(docOrder, jsonEntries)
	if len(onlyDoc) > 0 {
		return managerAllowlistDie(stderr,
			"documented but not in %s: %s — the doc promises an entry the system will not honour.",
			jsonPath, strings.Join(onlyDoc, ", "))
	}

	var mismatched []string
	for _, prefix := range docOrder {
		docEntry := docEntries[prefix]
		jsonEntry := jsonEntries[prefix]
		if managerAllowlistSignature(docEntry) != managerAllowlistSignature(jsonEntry) {
			mismatched = append(mismatched, fmt.Sprintf("%q — doc says %s, JSON says %s",
				prefix, managerAllowlistSignature(docEntry), managerAllowlistSignature(jsonEntry)))
		}
	}
	if len(mismatched) > 0 {
		return managerAllowlistDie(stderr,
			"the two artifacts disagree about what an entry DOES:\n  %s",
			strings.Join(mismatched, "\n  "))
	}

	fixtureForms, fail := managerAllowlistFixtureForms(fixturePath, stderr)
	if fail {
		return 1
	}
	docForms, fail := managerAllowlistDocForms(lines, docPath, stderr)
	if fail {
		return 1
	}
	formsOnlyDoc := managerAllowlistSetDiff(docForms, fixtureForms)
	if len(formsOnlyDoc) > 0 {
		return managerAllowlistDie(stderr,
			"documented operator-only forms no fixture case exercises: %s",
			strings.Join(formsOnlyDoc, ", "))
	}
	formsOnlyFixture := managerAllowlistSetDiff(fixtureForms, docForms)
	if len(formsOnlyFixture) > 0 {
		return managerAllowlistDie(stderr,
			"fixture forms the doc never describes: %s", strings.Join(formsOnlyFixture, ", "))
	}

	fmt.Fprintf(stdout,
		"check-manager-allowlist: %d entries agree between the doc and the JSON, "+
			"including tool, exact and confine; %d operator-only forms agree between the "+
			"doc and the fixture.\n",
		len(jsonEntries), len(docForms))
	return 0
}

// managerAllowlistDie prints the script's failure line and returns its exit code.
func managerAllowlistDie(stderr io.Writer, format string, args ...any) int {
	fmt.Fprintf(stderr, "check-manager-allowlist: "+format+"\n", args...)
	return 1
}

// managerAllowlistDocEntries parses the doc's entry table — the first table whose header names a
// "Prefix" column. Rows are matched positionally rather than by any markdown parser: this is a
// fixed four-column contract, and a lenient parse would report "no rows" on a reshaped table — the
// same empty result a correct empty list produces.
func managerAllowlistDocEntries(
	lines []string,
	docPath string,
	stderr io.Writer,
) (map[string]managerAllowlistEntry, []string, bool) {
	headerIndex := managerAllowlistFindHeader(lines, managerAllowlistToolHeaderRe)
	if headerIndex == -1 {
		managerAllowlistDie(stderr, `%s has no entry table with a "Tool | Prefix" header.`, docPath)
		return nil, nil, true
	}
	entries := map[string]managerAllowlistEntry{}
	var order []string
	for i := headerIndex + 2; i < len(lines); i++ {
		line := lines[i]
		if !strings.HasPrefix(line, "|") {
			break
		}
		cells := managerAllowlistCells(line)
		tool := managerAllowlistUnquote(managerAllowlistCell(cells, 1))
		prefix := managerAllowlistUnquote(managerAllowlistCell(cells, 2))
		if prefix == "" {
			continue
		}
		if _, exists := entries[prefix]; exists {
			managerAllowlistDie(stderr,
				`%s lists "%s" twice — which entry matched would be undecidable.`, docPath, prefix)
			return nil, nil, true
		}
		exact, confine := managerAllowlistParseConfinement(managerAllowlistCell(cells, 3))
		entries[prefix] = managerAllowlistEntry{tool: tool, exact: exact, confine: confine}
		order = append(order, prefix)
	}
	if len(entries) == 0 {
		managerAllowlistDie(stderr, `%s's entry table parsed to zero rows.`, docPath)
		return nil, nil, true
	}
	return entries, order, false
}

// managerAllowlistJSONEntries parses server/manager-allowlist.json's `entries` list.
func managerAllowlistJSONEntries(
	jsonPath string,
	stderr io.Writer,
) (map[string]managerAllowlistEntry, []string, bool) {
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		managerAllowlistDie(stderr,
			"%s is unreadable or not JSON (%v).", jsonPath, err)
		return nil, nil, true
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		managerAllowlistDie(stderr,
			"%s is unreadable or not JSON (%v).", jsonPath, err)
		return nil, nil, true
	}
	entriesRaw, ok := top["entries"]
	if !ok {
		managerAllowlistDie(stderr, `%s carries no "entries" list.`, jsonPath)
		return nil, nil, true
	}
	var list []map[string]json.RawMessage
	if err = json.Unmarshal(entriesRaw, &list); err != nil {
		managerAllowlistDie(stderr, `%s carries no "entries" list.`, jsonPath)
		return nil, nil, true
	}
	entries := map[string]managerAllowlistEntry{}
	var order []string
	for _, entry := range list {
		prefix := strings.TrimSpace(managerAllowlistJSONString(entry["prefix"]))
		if prefix == "" {
			managerAllowlistDie(stderr, "%s carries an entry with an empty prefix.", jsonPath)
			return nil, nil, true
		}
		if _, exists := entries[prefix]; exists {
			managerAllowlistDie(stderr,
				`%s lists "%s" twice — which entry matched would be undecidable.`, jsonPath, prefix)
			return nil, nil, true
		}
		tool := managerAllowlistJSONString(entry["tool"])
		exact := strings.TrimSpace(string(entry["exact"])) == "true"
		confine := managerAllowlistJSONString(entry["confine"])
		entries[prefix] = managerAllowlistEntry{tool: tool, exact: exact, confine: confine}
		order = append(order, prefix)
	}
	return entries, order, false
}

// managerAllowlistFixtureForms returns the forms the shared fixture exercises, in first-seen
// order.
func managerAllowlistFixtureForms(
	fixturePath string,
	stderr io.Writer,
) ([]string, bool) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		managerAllowlistDie(stderr,
			"%s is unreadable or not JSON (%v) — the tier classifier has no contract.",
			fixturePath, err)
		return nil, true
	}
	var fixture struct {
		Cases []map[string]json.RawMessage `json:"cases"`
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		managerAllowlistDie(stderr,
			"%s is unreadable or not JSON (%v) — the tier classifier has no contract.",
			fixturePath, err)
		return nil, true
	}
	seen := map[string]bool{}
	var forms []string
	for _, c := range fixture.Cases {
		form := managerAllowlistJSONString(c["form"])
		if form == "" || seen[form] {
			continue
		}
		seen[form] = true
		forms = append(forms, form)
	}
	return forms, false
}

// managerAllowlistDocForms returns the operator-only forms from the doc's `| Form |` table.
func managerAllowlistDocForms(
	lines []string,
	docPath string,
	stderr io.Writer,
) ([]string, bool) {
	formHeader := managerAllowlistFindHeader(lines, managerAllowlistFormHeaderRe)
	if formHeader == -1 {
		managerAllowlistDie(stderr,
			`%s has no operator-only table with a "Form" header.`, docPath)
		return nil, true
	}
	seen := map[string]bool{}
	var forms []string
	for _, line := range lines[formHeader+2:] {
		if !strings.HasPrefix(line, "|") {
			break
		}
		cell := strings.TrimSpace(managerAllowlistCell(managerAllowlistCells(line), 1))
		m := managerAllowlistFormCellRe.FindStringSubmatch(cell)
		if m == nil {
			managerAllowlistDie(stderr,
				"%s operator-only row has a Form cell that is not one backticked name: %s",
				docPath, cell)
			return nil, true
		}
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		forms = append(forms, m[1])
	}
	return forms, false
}

// managerAllowlistSignature renders the (tool, exact, confine) signature both artifacts must
// agree on.
func managerAllowlistSignature(e managerAllowlistEntry) string {
	confine := e.confine
	if confine == "" {
		confine = "none"
	}
	return fmt.Sprintf("%s|exact=%t|confine=%s", e.tool, e.exact, confine)
}

// managerAllowlistParseConfinement parses the doc's Confinement cell: a comma-separated list of
// machine names in backticks, or `any path`.
func managerAllowlistParseConfinement(cell string) (bool, string) {
	text := managerAllowlistUnquote(cell)
	if text == "" || text == "any path" {
		return false, ""
	}
	exact := false
	confine := ""
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "exact" {
			exact = true
			continue
		}
		if confine == "" {
			confine = part
		}
	}
	return exact, confine
}

// managerAllowlistFindHeader returns the index of the first line matching re, or -1.
func managerAllowlistFindHeader(lines []string, re *regexp.Regexp) int {
	for i, line := range lines {
		if re.MatchString(line) {
			return i
		}
	}
	return -1
}

// managerAllowlistCells splits a markdown table row on `|` and trims each cell, matching the
// script's positional parse.
func managerAllowlistCells(line string) []string {
	parts := strings.Split(line, "|")
	cells := make([]string, len(parts))
	for i, part := range parts {
		cells[i] = strings.TrimSpace(part)
	}
	return cells
}

// managerAllowlistCell returns cells[i] or "" when the row is short.
func managerAllowlistCell(cells []string, i int) string {
	if i >= len(cells) {
		return ""
	}
	return cells[i]
}

// managerAllowlistUnquote strips backticks and trims spaces.
func managerAllowlistUnquote(cell string) string {
	return strings.TrimSpace(strings.ReplaceAll(cell, "`", ""))
}

// managerAllowlistJSONString returns a JSON string value, or "" when absent/null/non-string.
func managerAllowlistJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// managerAllowlistOnly returns the values of order that are absent from other, in order.
func managerAllowlistOnly(order []string, other map[string]managerAllowlistEntry) []string {
	var out []string
	for _, key := range order {
		if _, ok := other[key]; !ok {
			out = append(out, key)
		}
	}
	return out
}

// managerAllowlistSetDiff returns the values of a that are absent from b, in a's order.
func managerAllowlistSetDiff(a, b []string) []string {
	inB := make(map[string]bool, len(b))
	for _, v := range b {
		inB[v] = true
	}
	var out []string
	for _, v := range a {
		if !inB[v] {
			out = append(out, v)
		}
	}
	return out
}
