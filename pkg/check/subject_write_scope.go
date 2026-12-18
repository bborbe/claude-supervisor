// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// subjectWriteScopeDoc is the doc carrying the write-scope table.
	subjectWriteScopeDoc = "docs/subject-resolution.md"
	// subjectWriteScopeImperative is the imperative the writers carry.
	subjectWriteScopeImperative = "§ *Reconcile the subject's status* **now**"
	// subjectWriteScopeParagraphMarker is the shared paragraph marker.
	subjectWriteScopeParagraphMarker = "**⚠️ Reconcile the subject's status — a step to run, not a reference to follow.**"
)

var (
	// subjectWriteScopeTableRow matches one write-scope table row.
	subjectWriteScopeTableRow = regexp.MustCompile(
		"(?m)^\\|\\s*`/(?:supervisor:)?((?:manager|goal|topic)-[a-z]+)`\\s*\\|\\s*yes\\s*\\|\\s*\\*\\*(yes|no)\\*\\*(.*)$")
	// subjectWriteScopeFrontmatter captures the frontmatter body.
	subjectWriteScopeFrontmatter = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---`)
	// subjectWriteScopeStepSlot matches the step word the paragraph must carry.
	subjectWriteScopeStepSlot = regexp.MustCompile(`before the (sweep|gate)\b`)
)

// subjectWriteScopeReasons are the two reasons a non-writer's row may state.
var subjectWriteScopeReasons = []string{"holds no `Bash(vault-cli:*)`", "read-only by its own contract"}

// subjectWriteScopeRequiredGrants are the binaries the section guarantees every writer holds.
var subjectWriteScopeRequiredGrants = []string{"Bash(awk:*)", "Bash(vault-cli:*)"}

// subjectWriteScopeRelocated maps the commands whose subject-resolution body moved into a
// step file to that step file.
var subjectWriteScopeRelocated = map[string]string{
	"goal-loop":   "commands/steps/goal-resolve.md",
	"goal-drive":  "commands/steps/goal-resolve.md",
	"topic-loop":  "commands/steps/topic-resolve.md",
	"topic-drive": "commands/steps/topic-resolve.md",
}

// subjectWriteScopeRow is one parsed table row.
type subjectWriteScopeRow struct {
	name    string
	verdict string
	tail    string
}

// subjectWriteScopeParagraph returns the invocation paragraph, bounded at the next blank
// line, marker or heading.
func subjectWriteScopeParagraph(text string) (string, bool) {
	start := strings.Index(text, subjectWriteScopeParagraphMarker)
	if start < 0 {
		return "", false
	}
	end := len(text)
	for _, bound := range []string{"\n\n", "\n**⚠️ ", "\n## "} {
		if idx := strings.Index(text[start:], bound); idx >= 0 {
			if pos := start + idx; pos < end {
				end = pos
			}
		}
	}
	return text[start:end], true
}

// subjectWriteScopeParseTable returns the table rows in document order.
func subjectWriteScopeParseTable(doc string) []subjectWriteScopeRow {
	matches := subjectWriteScopeTableRow.FindAllStringSubmatch(doc, -1)
	rows := make([]subjectWriteScopeRow, 0, len(matches))
	for _, match := range matches {
		rows = append(rows, subjectWriteScopeRow{name: match[1], verdict: match[2], tail: match[3]})
	}
	return rows
}

// subjectWriteScopeIsFile reports whether path exists and is not a directory.
func subjectWriteScopeIsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// subjectWriteScopeDistinct returns the distinct names in first-seen order and the last
// verdict per name (the Python dict's behaviour).
func subjectWriteScopeDistinct(table []subjectWriteScopeRow) ([]string, map[string]string) {
	order := make([]string, 0, len(table))
	verdicts := make(map[string]string, len(table))
	for _, row := range table {
		if _, exists := verdicts[row.name]; !exists {
			order = append(order, row.name)
		}
		verdicts[row.name] = row.verdict
	}
	return order, verdicts
}

// subjectWriteScopeRowFailures runs the per-row writer/non-writer body assertions and
// returns the folded writer paragraphs keyed by file in first-seen order.
func subjectWriteScopeRowFailures(
	root string, table []subjectWriteScopeRow,
) ([]string, []string, map[string]string) {
	order, verdicts := subjectWriteScopeDistinct(table)
	failures := []string{}
	writerOrder := []string{}
	writers := map[string]string{}

	for _, name := range order {
		verdict := verdicts[name]
		rel, ok := subjectWriteScopeRelocated[name]
		if !ok {
			rel = "commands/" + name + ".md"
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		if !subjectWriteScopeIsFile(path) {
			failures = append(failures, fmt.Sprintf("%s: named in the table but missing", rel))
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: unreadable: %v", rel, err))
			continue
		}
		text := batch10NormalizeNewlines(string(data))
		carries := strings.Contains(text, subjectWriteScopeImperative)

		if verdict == "yes" {
			para, failure := subjectWriteScopeWriterParagraph(rel, text, carries)
			if failure != "" {
				failures = append(failures, failure)
				continue
			}
			if _, exists := writers[rel]; !exists {
				writerOrder = append(writerOrder, rel)
			}
			writers[rel] = subjectWriteScopeStepSlot.ReplaceAllString(para, "before the <STEP>")
			continue
		}
		if carries {
			failures = append(failures, fmt.Sprintf(
				"%s: the table calls it a non-writer, but its body carries the imperative "+
					"reconcile invocation — the file would instruct a vault write it is not "+
					"permitted to make", rel))
		}
		if !strings.Contains(text, "Reconcile the subject's status") {
			failures = append(failures, fmt.Sprintf(
				"%s: a non-writer that never names the section — its silence reads as a "+
					"missing step rather than a stated carve-out", rel))
		}
	}
	return failures, writerOrder, writers
}

// subjectWriteScopeWriterParagraph returns the writer's paragraph or the failure naming why
// it could not be used.
func subjectWriteScopeWriterParagraph(rel, text string, carries bool) (string, string) {
	if !carries {
		return "", fmt.Sprintf(
			"%s: the table calls it a writer, but its body carries no reconcile invocation — "+
				"the rule would never fire", rel)
	}
	para, ok := subjectWriteScopeParagraph(text)
	if !ok {
		return "", fmt.Sprintf("%s: carries the invocation but not the shared paragraph marker", rel)
	}
	if !strings.Contains(para, subjectWriteScopeDoc) {
		return "", fmt.Sprintf(
			"%s: its invocation paragraph does not name its home (%s) — the writers' "+
				"paragraphs matching is not enough if they both stopped pointing at the rule",
			rel, subjectWriteScopeDoc)
	}
	if !subjectWriteScopeStepSlot.MatchString(para) {
		return "", fmt.Sprintf(
			"%s: its invocation paragraph carries no step word matching %s — the fold never "+
				"fired, so the two writers are being compared as literals",
			rel, subjectWriteScopeStepSlot.String())
	}
	return para, ""
}

// subjectWriteScopeNonWriterReasons asserts every non-writer row states the reason its
// frontmatter implies.
func subjectWriteScopeNonWriterReasons(root string, table []subjectWriteScopeRow) []string {
	failures := []string{}
	for _, row := range table {
		if row.verdict != "no" {
			continue
		}
		rel := "commands/" + row.name + ".md"
		path := filepath.Join(root, filepath.FromSlash(rel))
		if !subjectWriteScopeIsFile(path) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: unreadable: %v", rel, err))
			continue
		}
		front := subjectWriteScopeFrontmatter.FindStringSubmatch(string(data))
		if front == nil {
			failures = append(failures, fmt.Sprintf(
				"%s: its frontmatter could not be read, so the table's claim about it was "+
					"never checked — failing closed rather than passing vacuously", rel))
			continue
		}
		holds := strings.Contains(front[1], "Bash(vault-cli:*)")
		expected := subjectWriteScopeReasons[0]
		holdsText := "holds no"
		if holds {
			expected = subjectWriteScopeReasons[1]
			holdsText = "holds"
		}
		if !strings.Contains(row.tail, expected) {
			failures = append(failures, fmt.Sprintf(
				"%s: the table calls it a non-writer, but its row does not state the reason "+
					"its frontmatter implies — expected `%s`, since it %s `Bash(vault-cli:*)`",
				rel, expected, holdsText))
		}
	}
	return failures
}

// subjectWriteScopeWriterGrants asserts every writer's command frontmatter carries the two
// grants the section guarantees.
func subjectWriteScopeWriterGrants(root string, table []subjectWriteScopeRow) []string {
	failures := []string{}
	for _, row := range table {
		if row.verdict != "yes" {
			continue
		}
		rel := "commands/" + row.name + ".md"
		path := filepath.Join(root, filepath.FromSlash(rel))
		if !subjectWriteScopeIsFile(path) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: unreadable: %v", rel, err))
			continue
		}
		front := subjectWriteScopeFrontmatter.FindStringSubmatch(string(data))
		if front == nil {
			failures = append(failures, fmt.Sprintf(
				"%s: the table calls it a writer, but its frontmatter could not be read, so "+
					"its grants were never checked", rel))
			continue
		}
		for _, grant := range subjectWriteScopeRequiredGrants {
			if !strings.Contains(front[1], grant) {
				failures = append(failures, fmt.Sprintf(
					"%s: the table calls it a writer, but its allowed-tools omits `%s` — the "+
						"section guarantees the writers are granted the binaries the rule "+
						"needs, and a pipeline reaching for an ungranted one parks on an "+
						"approval the command was never scoped for", rel, grant))
			}
		}
	}
	return failures
}

// subjectWriteScopeCompareParagraphs compares the writers' folded paragraphs when there is
// more than one.
func subjectWriteScopeCompareParagraphs(writerOrder []string, writers map[string]string) []string {
	if len(writers) <= 1 {
		return nil
	}
	firstRel := writerOrder[0]
	first := writers[firstRel]
	failures := []string{}
	for _, rel := range writerOrder[1:] {
		if writers[rel] != first {
			failures = append(failures, fmt.Sprintf(
				"%s: its invocation paragraph differs from %s's outside the step slot — the "+
					"copies have drifted; edit both together", rel, firstRel))
		}
	}
	return failures
}

// subjectWriteScopeCheck returns the failure strings and the command/writer counts for the
// tree at root.
func subjectWriteScopeCheck(root string) ([]string, int, int) {
	docPath := filepath.Join(root, filepath.FromSlash(subjectWriteScopeDoc))
	docData, err := os.ReadFile(docPath)
	if err != nil {
		return []string{fmt.Sprintf("%s: unreadable: %v", subjectWriteScopeDoc, err)}, 0, 0
	}
	table := subjectWriteScopeParseTable(batch10NormalizeNewlines(string(docData)))
	order, _ := subjectWriteScopeDistinct(table)

	failures := []string{}
	if len(table) != 8 || len(order) != len(table) {
		failures = append(failures, fmt.Sprintf(
			"%s: the write-scope table has %d row(s) naming %d distinct command(s), expected 8 "+
				"of each (four per tier) — a table that does not enumerate every resolving "+
				"command exactly once cannot be checked", subjectWriteScopeDoc, len(table), len(order)))
	}
	writerRows := 0
	for _, row := range table {
		if row.verdict == "yes" {
			writerRows++
		}
	}
	if writerRows != 4 {
		failures = append(failures, fmt.Sprintf(
			"%s: the write-scope table names %d writer(s), expected 4 (one loop and one drive "+
				"per tier) — the cross-copy paragraph comparison is gated on more than one, so "+
				"fewer means it compares nothing while this run reports green",
			subjectWriteScopeDoc, writerRows))
	}

	rowFailures, writerOrder, writers := subjectWriteScopeRowFailures(root, table)
	failures = append(failures, rowFailures...)
	failures = append(failures, subjectWriteScopeNonWriterReasons(root, table)...)
	failures = append(failures, subjectWriteScopeWriterGrants(root, table)...)
	failures = append(failures, subjectWriteScopeCompareParagraphs(writerOrder, writers)...)
	return failures, len(order), len(writers)
}

// runSubjectWriteScope ports scripts/check-subject-write-scope.py: the reconcile's
// write-scope table must stay true of the commands it names.
func runSubjectWriteScope(root string, args []string, stdout, stderr io.Writer) int {
	failures, commands, writers := subjectWriteScopeCheck(root)
	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-subject-write-scope: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"subject-write-scope ok: the table names %d command(s), %d writer(s) carry the "+
			"invocation, the rest carry a stated carve-out, and the writers' paragraphs match "+
			"outside the step slot\n", commands, writers)
	return 0
}
