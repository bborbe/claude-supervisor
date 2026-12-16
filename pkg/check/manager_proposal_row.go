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
	"sort"
	"strings"
)

// managerProposalStep/managerProposalCommand name the banned step file and command.
const (
	managerProposalStep    = "propose-manager.md"
	managerProposalCommand = "claude-wrapper propose-managers"
)

// managerProposalFlag matches the posting flag, token-bounded: `--postpone`/`--post-x`
// are not it, `--post=value` is. RE2 has no lookahead, so `[^-\w]|$` stands in for
// `(?![-\w])` — it matches a following non-word/non-hyphen char or end of string.
var managerProposalFlag = regexp.MustCompile(`--post([^-\w]|$)`)

// managerProposalHeader are the four router-table labels.
var managerProposalHeader = []string{"#", "Step", "When", "File"}

// managerProposalRow is one parsed router row.
type managerProposalRow struct {
	number string
	step   string
	when   string
	files  string
}

// runManagerProposalRow ports check-manager-proposal-row.py: no router table may route a
// manager-proposal step. Only `| # | Step | When | File |` cells are read, never whole files.
func runManagerProposalRow(root string, _ []string, stdout, stderr io.Writer) int {
	commandsDir := filepath.Join(root, "commands")
	routers, err := filepath.Glob(filepath.Join(commandsDir, "*.md"))
	if err != nil {
		fmt.Fprintf(stderr, "manager-proposal-row FAILED: %v\n", err)
		return 1
	}
	sort.Strings(routers)
	if len(routers) == 0 {
		fmt.Fprintf(stderr,
			"manager-proposal-row FAILED: no router command found under commands.\n"+
				"      A green run over nothing is not coverage.\n")
		return 1
	}

	var failures []string
	checked := 0
	for _, router := range routers {
		rel := "commands/" + filepath.Base(router)
		rows, readErr := managerProposalRows(router)
		if readErr != nil {
			failures = append(failures, fmt.Sprintf("%s: unreadable — %v", rel, readErr))
			continue
		}
		for _, row := range rows {
			checked++
			if managerProposalNamesStep(row.files) {
				failures = append(failures, fmt.Sprintf(
					"%s: row %s (%s) routes steps/%s.\n"+
						"      The fleet round must not propose managers. Remove the row.",
					rel, row.number, row.step, managerProposalStep))
			} else if managerProposalRunsScript(row.step, row.when, row.files) {
				failures = append(failures, fmt.Sprintf(
					"%s: row %s (%s) runs `%s --post` inline.\n"+
						"      The fleet round must not propose managers. Remove the row.",
					rel, row.number, row.step, managerProposalCommand))
			}
		}
	}
	if checked == 0 {
		failures = append(failures, fmt.Sprintf(
			"recognised 0 router rows across %d command file(s).\n"+
				"      The parser matched no `| # | Step | When | File |` table — a green run here would be vacuous.",
			len(routers)))
	}
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "manager-proposal-row FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout, "manager-proposal-row ok: %d router row(s) route no manager proposal\n", checked)
	return 0
}

// managerProposalRows parses the router tables in one command file.
func managerProposalRows(path string) ([]managerProposalRow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	var rows []managerProposalRow
	i := 0
	for i < len(lines) {
		idx := managerProposalHeaderIndex(lines[i])
		if idx == nil {
			i++
			continue
		}
		width := 0
		for _, col := range idx {
			if col+1 > width {
				width = col + 1
			}
		}
		j := i + 1
		if j < len(lines) && isSeparator(lines[j]) {
			j++
		}
		for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
			c := cells(lines[j])
			if len(c) >= width {
				rows = append(rows, managerProposalRow{
					number: c[idx["#"]],
					step:   c[idx["Step"]],
					when:   c[idx["When"]],
					files:  c[idx["File"]],
				})
			}
			j++
		}
		i = j
	}
	return rows, nil
}

// managerProposalHeaderIndex returns label→column when the line carries all four labels.
func managerProposalHeaderIndex(line string) map[string]int {
	c := cells(line)
	idx := make(map[string]int, len(managerProposalHeader))
	for _, label := range managerProposalHeader {
		col := -1
		for i, cell := range c {
			if cell == label {
				col = i
				break
			}
		}
		if col == -1 {
			return nil
		}
		idx[label] = col
	}
	return idx
}

// managerProposalBackticked returns the first backticked token in cell, else the cell.
func managerProposalBackticked(cell string) string {
	if m := regexp.MustCompile("`([^`]+)`").FindStringSubmatch(cell); m != nil {
		return m[1]
	}
	return cell
}

// managerProposalNamesStep reports whether a File cell names the banned step file, alone or
// as one of several `·`-separated parts.
func managerProposalNamesStep(fileCell string) bool {
	for _, part := range strings.Split(fileCell, "·") {
		bt := strings.TrimSpace(managerProposalBackticked(part))
		if bt == "" {
			continue
		}
		token := strings.Fields(bt)[0]
		if filepath.Base(token) == managerProposalStep {
			return true
		}
	}
	return false
}

// managerProposalRunsScript reports whether an inline row runs the banned command with --post.
func managerProposalRunsScript(textCells ...string) bool {
	joined := strings.Join(textCells, " ")
	return strings.Contains(joined, managerProposalCommand) && managerProposalFlag.MatchString(joined)
}
