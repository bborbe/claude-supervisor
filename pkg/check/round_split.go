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
	"strconv"
	"strings"
)

// The fleet round's row split is stated in four places and they must agree: the router's own
// list (`commands/fleet-drive.md`), the dispatch instruction (`commands/steps/round-dispatch.md`)
// and the delegate's agent file twice — the rows it runs (§ 1) and the rows it leaves alone
// (§ 2).
//
// Why this needs a check rather than care: the split was moved on 2026-11-19 and the first cut
// edited three of the four places; the review found the fourth still telling the delegate that a
// moved row was the manager's, which re-owned it in prose the move depended on. A row can be
// assigned twice or not at all while every file stays individually well-formed and every other
// check passes — so nothing else in CI can notice.
//
// What this proves, and what it does not: it proves the four statements name the same sets. It
// does NOT prove the split is right — a row assigned to the wrong session in all four places
// passes here.
const (
	roundSplitRouterRel   = "commands/fleet-drive.md"
	roundSplitDispatchRel = "commands/steps/round-dispatch.md"
	roundSplitAgentRel    = "agents/fleet-round.md"

	roundSplitRouterMarker = "run in `supervisor:fleet-round`"
	roundSplitTableHeader  = "| # | Step | When | File |"

	roundSplitAgentRunHeading   = "## 1. The rows you run"
	roundSplitAgentLeaveHeading = "## 2. The rows you leave alone"
	roundSplitAgentOwnHeading   = "## 3. Read your own"
)

var (
	// roundSplitRowRe matches one row token: `0`, `5b`.
	roundSplitRowRe = regexp.MustCompile(`\d+b?`)
	// roundSplitTableRowRe matches a router/agent table row's `#` cell, which may carry a `d`
	// sub-row (`5d`).
	roundSplitTableRowRe = regexp.MustCompile(`(?m)^\| (\d+b?d?) \|`)

	roundSplitRouterDelegateRe = regexp.MustCompile(
		"rows ([^;]+) run in `supervisor:fleet-round`")
	roundSplitRouterManagerRe    = regexp.MustCompile(`; ([^;—]+?) stay(?: here)?[:—]`)
	roundSplitDispatchDelegateRe = regexp.MustCompile(`runs rows ([^—]+?) —`)
	roundSplitDispatchManagerRe  = regexp.MustCompile(`You keep rows ([^:]+?):`)
)

// roundSplit is one statement of the split: which rows go to the delegate and which stay.
type roundSplit struct {
	delegate map[string]struct{}
	manager  map[string]struct{}
}

// runRoundSplit ports check-round-split.py: the four statements name the same sets, no row is
// assigned to both sessions, and the router table carries no row assigned to neither.
func runRoundSplit(root string, _ []string, stdout, stderr io.Writer) int {
	router, fail := roundSplitRouter(root)
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}
	dispatch, fail := roundSplitDispatch(root)
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}
	agent, fail := roundSplitAgent(root)
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}

	problems := roundSplitProblems(router, dispatch, agent)

	// Pairwise agreement is not coverage: a row dropped from ALL four places passes pairwise.
	// The router table is the population, so the union must cover it.
	table, fail := roundSplitRouterRows(root)
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}
	if uncovered := roundSplitMinus(table, roundSplitUnion(router)); len(uncovered) > 0 {
		problems = append(problems, fmt.Sprintf(
			"row(s) in the router table assigned to NEITHER session: %s",
			pyListRepr(roundSplitSortedKeys(uncovered))))
	}

	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintf(stderr, "FAIL: %s\n", problem)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"round-split ok: %d delegate row(s) and %d manager row(s) agree across the router, "+
			"the dispatch instruction and both agent tables\n",
		len(router.delegate), len(router.manager))
	return 0
}

// roundSplitRouter parses the router's own row-split line.
func roundSplitRouter(root string) (roundSplit, string) {
	text, err := os.ReadFile(filepath.Join(root, roundSplitRouterRel))
	if err != nil {
		return roundSplit{}, "FAIL: " + roundSplitRouterRel + " carries no router table"
	}
	line := ""
	for _, candidate := range strings.Split(string(text), "\n") {
		if strings.Contains(candidate, roundSplitRouterMarker) {
			line = candidate
			break
		}
	}
	if line == "" {
		return roundSplit{}, "FAIL: " + roundSplitRouterRel + " carries no row-split line"
	}
	delegate := roundSplitRouterDelegateRe.FindStringSubmatch(line)
	manager := roundSplitRouterManagerRe.FindStringSubmatch(line)
	if delegate == nil || manager == nil {
		return roundSplit{}, "FAIL: the row-split line does not parse"
	}
	return roundSplit{
		delegate: roundSplitExpand(delegate[1]),
		manager:  roundSplitExpand(manager[1]),
	}, ""
}

// roundSplitRouterRows returns every row number in the router's own table — the population the
// other three statements must cover.
func roundSplitRouterRows(root string) (map[string]struct{}, string) {
	text, err := os.ReadFile(filepath.Join(root, roundSplitRouterRel))
	if err != nil || !strings.Contains(string(text), roundSplitTableHeader) {
		return nil, "FAIL: " + roundSplitRouterRel + " carries no router table"
	}
	return roundSplitRowCells(string(text)), ""
}

// roundSplitDispatch parses the dispatch instruction's two runs.
func roundSplitDispatch(root string) (roundSplit, string) {
	text, err := os.ReadFile(filepath.Join(root, roundSplitDispatchRel))
	if err != nil {
		return roundSplit{}, "FAIL: " + roundSplitDispatchRel + " does not parse"
	}
	delegate := roundSplitDispatchDelegateRe.FindStringSubmatch(string(text))
	manager := roundSplitDispatchManagerRe.FindStringSubmatch(string(text))
	if delegate == nil || manager == nil {
		return roundSplit{}, "FAIL: " + roundSplitDispatchRel + " does not parse"
	}
	return roundSplit{
		delegate: roundSplitExpand(delegate[1]),
		manager:  roundSplitExpand(manager[1]),
	}, ""
}

// roundSplitAgent parses the delegate's own two tables.
func roundSplitAgent(root string) (roundSplit, string) {
	text, err := os.ReadFile(filepath.Join(root, roundSplitAgentRel))
	if err != nil {
		return roundSplit{}, "FAIL: " + roundSplitAgentRel + " headings not found"
	}
	body := string(text)
	head := strings.Index(body, roundSplitAgentRunHeading)
	mid := strings.Index(body, roundSplitAgentLeaveHeading)
	tail := strings.Index(body, roundSplitAgentOwnHeading)
	if head < 0 || mid < 0 || tail < 0 {
		return roundSplit{}, "FAIL: " + roundSplitAgentRel + " headings not found"
	}
	return roundSplit{
		delegate: roundSplitRowCells(body[head:mid]),
		manager:  roundSplitRowCells(body[mid:tail]),
	}, ""
}

// roundSplitProblems collects the double-assignment and pairwise-disagreement findings.
func roundSplitProblems(router, dispatch, agent roundSplit) []string {
	var problems []string
	for _, statement := range []struct {
		name  string
		split roundSplit
	}{
		{"router", router},
		{"dispatch", dispatch},
		{"agent", agent},
	} {
		if both := roundSplitIntersect(statement.split); len(both) > 0 {
			problems = append(problems, fmt.Sprintf("%s: assigned to BOTH sessions: %s",
				statement.name, pyListRepr(roundSplitSortedKeys(both))))
		}
	}
	problems = append(problems, roundSplitDisagreement(
		"router and dispatch disagree on the delegate's rows", router.delegate,
		"dispatch", dispatch.delegate)...)
	problems = append(problems, roundSplitDisagreement(
		"router and the agent's § 1 disagree", router.delegate,
		"agent", agent.delegate)...)
	problems = append(problems, roundSplitDisagreement(
		"router and dispatch disagree on the manager's rows", router.manager,
		"dispatch", dispatch.manager)...)
	problems = append(problems, roundSplitDisagreement(
		"router and the agent's § 2 disagree", router.manager,
		"agent", agent.manager)...)
	return problems
}

// roundSplitDisagreement renders one pairwise finding when the two sides differ, naming the rows
// unique to each; two agreeing sets produce no finding. The left side is always the router, which
// is why its name is not a parameter.
func roundSplitDisagreement(
	label string, left map[string]struct{}, rightName string, right map[string]struct{},
) []string {
	onlyLeft := roundSplitMinus(left, right)
	onlyRight := roundSplitMinus(right, left)
	if len(onlyLeft) == 0 && len(onlyRight) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s: only-router=%s only-%s=%s",
		label, pyListRepr(roundSplitSortedKeys(onlyLeft)),
		rightName, pyListRepr(roundSplitSortedKeys(onlyRight)))}
}

// roundSplitRowCells returns the base row numbers of every table row in a block of markdown.
func roundSplitRowCells(block string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, m := range roundSplitTableRowRe.FindAllStringSubmatch(block, -1) {
		out[roundSplitBase(m[1])] = struct{}{}
	}
	return out
}

// roundSplitExpand expands a comma-separated run of rows: `0, 2–10, 12` → {0, 2..10, 12}. An en
// dash is a range; a comma is a break.
func roundSplitExpand(run string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, part := range strings.Split(run, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if roundSplitAddRange(out, part) {
			continue
		}
		for _, token := range roundSplitRowRe.FindAllString(part, -1) {
			if token != "" {
				out[roundSplitBase(token)] = struct{}{}
			}
		}
	}
	return out
}

// roundSplitAddRange adds an `lo–hi` range to out and reports whether part was one.
func roundSplitAddRange(out map[string]struct{}, part string) bool {
	if !strings.Contains(part, "–") {
		return false
	}
	lo, hi, _ := strings.Cut(part, "–")
	lo, hi = strings.TrimSpace(lo), strings.TrimSpace(hi)
	if !roundSplitAllDigits(lo) || !roundSplitAllDigits(hi) {
		return false
	}
	first, firstErr := strconv.Atoi(lo)
	last, lastErr := strconv.Atoi(hi)
	if firstErr != nil || lastErr != nil {
		return false
	}
	for n := first; n <= last; n++ {
		out[strconv.Itoa(n)] = struct{}{}
	}
	return true
}

// roundSplitBase maps `5b` and `5d` onto `5` — a sub-row rides its parent, so the router's `2–10`
// covers 5b and 5d.
func roundSplitBase(row string) string {
	return strings.TrimRight(row, "bd")
}

// roundSplitAllDigits reports whether s is one or more ASCII digits, matching Python's
// str.isdigit() for the row tokens this check reads.
func roundSplitAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// roundSplitIntersect returns the rows assigned to both sessions in one statement.
func roundSplitIntersect(s roundSplit) map[string]struct{} {
	out := make(map[string]struct{})
	for row := range s.delegate {
		if _, ok := s.manager[row]; ok {
			out[row] = struct{}{}
		}
	}
	return out
}

// roundSplitUnion returns every row either session is assigned in one statement.
func roundSplitUnion(s roundSplit) map[string]struct{} {
	out := make(map[string]struct{}, len(s.delegate)+len(s.manager))
	for row := range s.delegate {
		out[row] = struct{}{}
	}
	for row := range s.manager {
		out[row] = struct{}{}
	}
	return out
}

// roundSplitMinus returns left \ right.
func roundSplitMinus(left, right map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{})
	for row := range left {
		if _, ok := right[row]; !ok {
			out[row] = struct{}{}
		}
	}
	return out
}

// roundSplitSortedKeys returns a row set's keys sorted, the order the failure messages print.
func roundSplitSortedKeys(rows map[string]struct{}) []string {
	out := make([]string, 0, len(rows))
	for row := range rows {
		out = append(out, row)
	}
	sort.Strings(out)
	return out
}
