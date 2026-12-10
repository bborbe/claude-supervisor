// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// necessityReader and necessityVerify are the two agents that carry the contract.
const (
	necessityReader = "agents/goal-sweep-reader.md"
	necessityVerify = "agents/goal-verify.md"
)

// necessityRowShape is one row shape, the number of stripped lines that must begin
// with it, and a human label.
type necessityRowShape struct {
	shape string
	want  int
	label string
}

// necessityRowShapes are the pinned row shapes and their exact site counts.
var necessityRowShapes = []necessityRowShape{
	{"needed: <task> — serves", 3, "the two-source `needed:` row"},
	{"needed: <task> — foundation for", 1, "the foundation row"},
	{"not needed: <task> — serves none of", 1, "the plain `not needed` row"},
	{"not needed: <task> — unproven:", 1, "the unproven `not needed` row"},
}

// necessityRetired is the source this change retires; a prefix match cannot see it.
const necessityRetired = "<goal sentence|SC<n>|DoD<n>>"

// necessityProductRow and necessitySummaryLine are the byte-identical pinned lines.
const necessityProductRow = "product: <task> — output of <goal> SC<n>"

const necessitySummaryLine = "Necessity: <M> needed · <K> not needed · <P> product — inverted set <M+K+P> of <N> tracked — over <topic page> (<member goals>)"

// necessityVerifyRule is the consumer's serving-row rule, matched by containment.
const necessityVerifyRule = "at least one serving row when any task serves"

// runNecessityTemplates ports check-necessity-templates.py: the widened necessity
// contract must stay pinned at its exact sites in the two agents that carry it.
func runNecessityTemplates(root string, _ []string, stdout, stderr io.Writer) int {
	readerRows, err := necessityLines(root, necessityReader)
	if err != nil {
		fmt.Fprintf(stderr, "necessity-templates FAILED: %v\n", err)
		return 1
	}
	verifyRows, err := necessityLines(root, necessityVerify)
	if err != nil {
		fmt.Fprintf(stderr, "necessity-templates FAILED: %v\n", err)
		return 1
	}

	for _, rs := range necessityRowShapes {
		found := beginningWith(readerRows, rs.shape)
		if len(found) != rs.want {
			fmt.Fprintf(stderr,
				"necessity-templates FAILED: %s begins %d line(s) with %s (%s), want exactly %d — "+
					"a site was dropped, duplicated or moved\n",
				necessityReader, len(found), rs.label, pyRepr(rs.shape), rs.want)
			return 1
		}
		if uniqueCount(found) != 1 {
			fmt.Fprintf(stderr,
				"necessity-templates FAILED: %s carries %s in more than one shape — the sites "+
					"are one contract and must read identically: %s\n",
				necessityReader, rs.label, pyListRepr(sortedUnique(found)))
			return 1
		}
	}

	if strings.Contains(strings.Join(readerRows, "\n"), necessityRetired) {
		fmt.Fprintf(stderr,
			"necessity-templates FAILED: %s still carries the retired goal-sentence source (%s) — "+
				"the 2026-10-08 narrowing removed it, and a prefix match cannot see it come back\n",
			necessityReader, pyRepr(necessityRetired))
		return 1
	}

	for _, pinned := range []struct {
		label string
		line  string
		want  int
	}{
		{"`product:` row", necessityProductRow, 1},
		{"summary line", necessitySummaryLine, 3},
	} {
		found := exactLines(readerRows, pinned.line)
		if len(found) != pinned.want {
			fmt.Fprintf(stderr,
				"necessity-templates FAILED: %s carries the pinned %s on %d line(s), want exactly %d — "+
					"it is deliberately unchanged by the widening, and the before/after comparison "+
					"depends on it\n", necessityReader, pinned.label, len(found), pinned.want)
			return 1
		}
	}

	rule := containing(verifyRows, necessityVerifyRule)
	if len(rule) != 2 {
		fmt.Fprintf(stderr,
			"necessity-templates FAILED: %s carries the serving-row rule on %d line(s), want "+
				"exactly 2 — without it a count passes as a finding\n", necessityVerify, len(rule))
		return 1
	}

	fmt.Fprintf(stdout,
		"necessity-templates ok: %d row shape(s) pinned at their exact sites; `product:` row and "+
			"summary line unchanged; manager-verify requires a serving row\n", len(necessityRowShapes))
	return 0
}

// necessityLines reads rel and returns its stripped lines.
func necessityLines(root, rel string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return nil, fmt.Errorf("%s does not exist", rel)
	}
	raw := strings.Split(string(data), "\n")
	out := make([]string, len(raw))
	for i, line := range raw {
		out[i] = strings.TrimSpace(line)
	}
	return out, nil
}

// beginningWith returns the rows that begin with shape.
func beginningWith(rows []string, shape string) []string {
	var out []string
	for _, row := range rows {
		if strings.HasPrefix(row, shape) {
			out = append(out, row)
		}
	}
	return out
}

// exactLines returns the rows equal to want.
func exactLines(rows []string, want string) []string {
	var out []string
	for _, row := range rows {
		if row == want {
			out = append(out, row)
		}
	}
	return out
}

// containing returns the rows that contain want.
func containing(rows []string, want string) []string {
	var out []string
	for _, row := range rows {
		if strings.Contains(row, want) {
			out = append(out, row)
		}
	}
	return out
}

// uniqueCount returns the number of distinct values in rows.
func uniqueCount(rows []string) int {
	return len(sortedUnique(rows))
}

// sortedUnique returns the distinct values of rows, sorted.
func sortedUnique(rows []string) []string {
	seen := make(map[string]struct{}, len(rows))
	var out []string
	for _, row := range rows {
		if _, ok := seen[row]; !ok {
			seen[row] = struct{}{}
			out = append(out, row)
		}
	}
	sort.Strings(out)
	return out
}

// pyListRepr renders a slice the way Python's list repr does — for the failure
// message that echoes the drifted shapes.
func pyListRepr(items []string) string {
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = pyRepr(item)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
