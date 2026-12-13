// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from scripts/tests/test_session_tiers_chain_keepers.py.
//
// docs/session-tiers.md § Keep-alive `### The chain` is the single home of the
// keep-alive contract. The table is prose, so a row whose Mechanism cell names a
// script that was renamed, split or deleted still reads as covered and nothing
// fails. This test is the mechanical half: it parses the table and fails when a
// tier loses its keeper.
//
// tierCount is an independent literal, not derived from the parse, so a parser
// that silently drops a row cannot also supply the number it is graded against.
// The Python file's own docstring still said 7; the code and the doc both carry
// 6 — the goal-manager slot retired 2026-11-24. Do not port the stale 7.
const (
	chainSection    = "## Keep-alive"
	chainSubsection = "### The chain"
	chainDocPath    = "../docs/session-tiers.md"
	// chainRepoRoot is the repo root from the pkg/ test working directory.
	chainRepoRoot = ".."

	tierCount            = 6
	minDistinctArtifacts = 6
	subagentDecision     = "no keeper, by decision 2026-11-08"
	subagentTier         = "Background sub-agent"
)

var (
	chainColumns     = []string{"Level", "Opened by", "Kept alive by", "Mechanism", "Guard"}
	// `pkg/` and `main_subcmd_` are here because the keepers are Go subcommands now:
	// `scripts/fleet-keeper.py` was deleted and `claude-wrapper fleet-keeper` is the live
	// keeper, whose implementation is `pkg/fleetkeeper/` behind
	// `main_subcmd_fleet_keeper.go`. The existence check below still applies to every
	// prefix, so a row naming a file that does not exist fails exactly as before.
	artifactPrefixes = []string{"scripts/", "commands/", "agents/", "pkg/", "main_subcmd_"}
	emptyCells       = map[string]bool{"": true, "—": true, "–": true, "-": true}
	backtickToken    = regexp.MustCompile("`([^`]+)`")
	separatorRow     = regexp.MustCompile(`^\|[\s:|-]+\|$`)
	tierNames        = []string{
		"Fleet manager",
		"Topic manager",
		"Goal",
		"Worker — task with a goal",
		"Worker — task with no goal",
		"Background sub-agent",
	}
)

type chainRow map[string]string

// sectionLines returns the lines under heading, up to the next heading of the
// same or a higher level.
func sectionLines(text, heading string) []string {
	lines := strings.Split(text, "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimSpace(line) == heading {
			start = index
			break
		}
	}
	if start == -1 {
		return nil
	}
	level := len(heading) - len(strings.TrimLeft(heading, "#"))
	var out []string
	for _, line := range lines[start+1:] {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "#") {
			depth := len(stripped) - len(strings.TrimLeft(stripped, "#"))
			if depth <= level {
				break
			}
		}
		out = append(out, line)
	}
	return out
}

// tableRows returns the data rows of the first markdown table in lines.
func tableRows(lines []string) []string {
	var rows []string
	seenHeader := false
	for _, line := range lines {
		stripped := strings.TrimSpace(line)
		if !strings.HasPrefix(stripped, "|") {
			if seenHeader && len(rows) > 0 {
				break
			}
			continue
		}
		if !seenHeader {
			seenHeader = true
			continue
		}
		if separatorRow.MatchString(stripped) {
			continue
		}
		rows = append(rows, stripped)
	}
	return rows
}

// cells splits one `|`-line into its trimmed cells.
func cells(rowLine string) []string {
	trimmed := strings.Trim(strings.TrimSpace(rowLine), "|")
	parts := strings.Split(trimmed, "|")
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	return parts
}

// parseChain returns the tier rows of the keep-alive chain table.
func parseChain(text string) ([]chainRow, error) {
	chain := sectionLines(strings.Join(sectionLines(text, chainSection), "\n"), chainSubsection)
	var rows []chainRow
	for _, raw := range tableRows(chain) {
		parsed := cells(raw)
		if len(parsed) != len(chainColumns) {
			return nil, fmt.Errorf(
				"chain row has %d cells, want %d: %s", len(parsed), len(chainColumns), raw,
			)
		}
		row := chainRow{}
		for index, column := range chainColumns {
			row[column] = parsed[index]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func parseChainMust(text string) []chainRow {
	rows, err := parseChain(text)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return rows
}

func tier(row chainRow) string {
	return strings.TrimSpace(strings.ReplaceAll(row["Level"], "*", ""))
}

// artifacts returns the backticked artifact paths in one cell; a `--flag` span
// is stripped to its first whitespace-delimited word.
func artifacts(cell string) []string {
	var found []string
	for _, match := range backtickToken.FindAllStringSubmatch(cell, -1) {
		token := strings.TrimSpace(match[1])
		if !hasAnyPrefix(token, artifactPrefixes) {
			continue
		}
		found = append(found, strings.Fields(token)[0])
	}
	return found
}

func hasAnyPrefix(token string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

func rowArtifacts(row chainRow) []string {
	return append(artifacts(row["Kept alive by"]), artifacts(row["Mechanism"])...)
}

func isKeeperless(row chainRow) bool {
	return emptyCells[strings.TrimSpace(row["Mechanism"])]
}

// keeperProblems returns every way the table fails its contract.
func keeperProblems(rows []chainRow, repoRoot string) []string {
	var problems []string
	for _, row := range rows {
		level := tier(row)
		if isKeeperless(row) {
			plain := strings.TrimSpace(strings.ReplaceAll(row["Kept alive by"], "*", ""))
			if !strings.Contains(plain, subagentDecision) {
				problems = append(problems, fmt.Sprintf(
					"%s: no keeper and no decision — Mechanism is empty but Kept alive by does not state %q",
					level, subagentDecision,
				))
			}
			continue
		}
		if strings.Contains(strings.ToLower(row["Kept alive by"]), "no keeper") {
			problems = append(problems, level+": Kept alive by claims no keeper but Mechanism names one")
		}
		for _, path := range rowArtifacts(row) {
			if _, err := os.Stat(filepath.Join(repoRoot, path)); err != nil {
				problems = append(problems, level+": keeper artifact does not exist: "+path)
			}
		}
	}
	return problems
}

func findChainRow(rows []chainRow, name string) chainRow {
	for _, row := range rows {
		if tier(row) == name {
			return row
		}
	}
	return nil
}

// chainRowIndex is the index of the first line in the chain subsection starting
// with prefix. Scoped to the subsection on purpose: `| **Fleet manager**` also
// opens a row of the tier-summary table above § Keep-alive.
func chainRowIndex(lines []string, prefix string) int {
	start := 0
	for index, line := range lines {
		if strings.TrimSpace(line) == chainSubsection {
			start = index
			break
		}
	}
	for index := start; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], prefix) {
			return index
		}
	}
	return -1
}

func rewriteSubagent(text, keptAlive string) string {
	lines := strings.Split(text, "\n")
	index := chainRowIndex(lines, "| **"+subagentTier+"**")
	parsed := cells(lines[index])
	parsed[2] = keptAlive
	lines[index] = "| " + strings.Join(parsed, " | ") + " |"
	return strings.Join(lines, "\n")
}

var _ = ginkgo.Describe("docs: the keep-alive chain table names a live keeper for every tier", func() {
	var (
		text string
		rows []chainRow
	)

	ginkgo.BeforeEach(func() {
		raw, err := os.ReadFile(chainDocPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred(),
			"docs/session-tiers.md is missing or unreadable")
		text = string(raw)
		rows = parseChainMust(text)
	})

	ginkgo.It("parses exactly six named tier rows", func() {
		gomega.Expect(rows).To(gomega.HaveLen(tierCount),
			"%d ≠ %d tier rows — a row was added, removed, or the table moved. The count is an "+
				"independent literal, so a parser that drops a row cannot grade itself.",
			len(rows), tierCount)

		got := make([]string, 0, len(rows))
		for _, row := range rows {
			got = append(got, tier(row))
		}
		gomega.Expect(got).To(gomega.ConsistOf(tierNames))
	})

	ginkgo.It("sees a removed row as five", func() {
		lines := strings.Split(text, "\n")
		index := chainRowIndex(lines, "| **Fleet manager**")
		gomega.Expect(index).To(gomega.BeNumerically(">=", 0))
		mutated := append(append([]string{}, lines[:index]...), lines[index+1:]...)
		gomega.Expect(parseChainMust(strings.Join(mutated, "\n"))).To(gomega.HaveLen(tierCount - 1))
	})

	ginkgo.It("resolves every keeper artifact, all of them", func() {
		distinct := map[string]bool{}
		var missing []string
		for _, row := range rows {
			for _, path := range rowArtifacts(row) {
				distinct[path] = true
				if _, err := os.Stat(filepath.Join(chainRepoRoot, path)); err != nil {
					missing = append(missing, tier(row)+": keeper artifact does not exist: "+path)
				}
			}
		}
		gomega.Expect(len(distinct)).To(gomega.BeNumerically(">=", minDistinctArtifacts),
			"the extractor found almost no artifacts — a broken pattern is indistinguishable "+
				"from a clean table")
		gomega.Expect(missing).To(gomega.BeEmpty(), strings.Join(missing, "\n"))
	})

	ginkgo.It("gives every keeper row at least one artifact", func() {
		var bare []string
		for _, row := range rows {
			if !isKeeperless(row) && len(rowArtifacts(row)) == 0 {
				bare = append(bare, tier(row))
			}
		}
		gomega.Expect(bare).To(gomega.BeEmpty(), "keeper rows naming no artifact: %v", bare)
	})

	ginkgo.It("satisfies the keeper contract over the real table", func() {
		problems := keeperProblems(rows, chainRepoRoot)
		gomega.Expect(problems).To(gomega.BeEmpty(), strings.Join(problems, "\n"))
	})

	ginkgo.It("names a dead non-first artifact", func() {
		row := findChainRow(rows, "Worker — task with a goal")
		gomega.Expect(row).NotTo(gomega.BeNil())
		paths := rowArtifacts(row)
		gomega.Expect(len(paths)).To(gomega.BeNumerically(">=", 2),
			"expected at least two artifacts in %q, got %v", tier(row), paths)
		dead := "scripts/this-artifact-was-renamed.py"
		mutatedCell := strings.Replace(row["Mechanism"], "`"+paths[1], "`"+dead, 1)
		gomega.Expect(mutatedCell).NotTo(gomega.Equal(row["Mechanism"]), "the mutation did not apply")
		mutated := strings.Replace(text, row["Mechanism"], mutatedCell, 1)
		problems := keeperProblems(parseChainMust(mutated), chainRepoRoot)
		gomega.Expect(problems).NotTo(gomega.BeEmpty(), "a dead non-first artifact went unreported")
		gomega.Expect(strings.Join(problems, "\n")).To(gomega.ContainSubstring(dead))
	})

	ginkgo.It("keeps the sub-agent row keeperless by decision", func() {
		row := findChainRow(rows, subagentTier)
		gomega.Expect(row).NotTo(gomega.BeNil())
		gomega.Expect(isKeeperless(row)).To(gomega.BeTrue(),
			"%s Mechanism should be empty", subagentTier)
		gomega.Expect(row["Kept alive by"]).To(gomega.ContainSubstring(subagentDecision))
	})

	ginkgo.It("passes a keeperless row carrying the decision literal", func() {
		mutated := rewriteSubagent(text, "**"+subagentDecision+"**")
		for _, problem := range keeperProblems(parseChainMust(mutated), chainRepoRoot) {
			gomega.Expect(problem).NotTo(gomega.ContainSubstring(subagentTier))
		}
	})

	ginkgo.It("fails a keeperless row without the decision literal", func() {
		mutated := rewriteSubagent(text, "**no keeper**")
		problems := keeperProblems(parseChainMust(mutated), chainRepoRoot)
		joined := strings.Join(problems, "\n")
		gomega.Expect(joined).To(gomega.ContainSubstring(subagentTier),
			"a keeperless row without the decision literal passed: %v", problems)
	})
})
