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

// goalRowCarrier is the file that states the goal-row rule in four places.
const goalRowCarrier = "agents/goal-sweep-reader.md"

// goalRowCarrierMin is the floor of carrier statements the guard requires.
const goalRowCarrierMin = 4

// goalRowExemption is the sentence naming the goal branch exempt from the
// absent-input rule.
const goalRowExemption = "The GOAL branch is exempt by construction"

// goalRowClause matches the one sentence every carrier is built around, tolerantly
// (an exact string sees only two of the four carriers).
var goalRowClause = regexp.MustCompile(
	`(?i)renders as its own row even with \*{0,2}0\*{0,2} tracked tasks`)

// goalRowRetracted are readings deliberately withdrawn; none may return as prose.
var goalRowRetracted = []string{
	"derived from its tasks' placement",
	"you never place a goal",
	"you place tasks, never goals",
}

// goalRowScanDirs are the directories the retraction scan covers.
var goalRowScanDirs = []string{"agents", "commands", "docs"}

// runGoalRowClause ports check-goal-row-clause.py: the goal-row rule must stay
// stated at least four times in its carrier, keep the goal-branch exemption, and
// none of the retracted readings may reappear across agents/commands/docs.
func runGoalRowClause(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, goalRowCarrier))
	if err != nil {
		fmt.Fprintf(stderr, "goal-row-clause FAILED: %s does not exist\n", goalRowCarrier)
		return 1
	}
	text := string(data)
	hits := len(goalRowClause.FindAllStringIndex(text, -1))
	if hits < goalRowCarrierMin {
		fmt.Fprintf(stderr,
			"goal-row-clause FAILED: %s states the clause %d time(s), want %d — the four "+
				"carriers are input 8's contract, step 7's frame paragraph, the optional-split "+
				"paragraph and the success_criteria bullet\n",
			goalRowCarrier, hits, goalRowCarrierMin)
		return 1
	}
	if !strings.Contains(text, goalRowExemption) {
		fmt.Fprintf(stderr,
			"goal-row-clause FAILED: %s dropped the goal-branch exemption (%s) — a goal-branch "+
				"sweep always has input 8 absent, so the absent-input rule must name that branch "+
				"as exempt or it deletes the root row of every goal-branch frame\n",
			goalRowCarrier, pyRepr(goalRowExemption))
		return 1
	}

	scanned, offenders := goalRowOffenders(root)
	if len(offenders) > 0 {
		for _, line := range offenders {
			fmt.Fprintf(stderr, "goal-row-clause FAILED: %s\n", line)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"goal-row-clause ok: the clause is stated %dx in %s, the goal-branch exemption is "+
			"stated, and none of the %d retracted readings appears across %d file(s) in %s\n",
		hits, goalRowCarrier, len(goalRowRetracted), scanned, strings.Join(goalRowScanDirs, ", "))
	return 0
}

// goalRowOffenders scans the markdown under the scan dirs for retracted readings
// and returns the file count scanned and one line per offender.
func goalRowOffenders(root string) (int, []string) {
	scanned := 0
	var offenders []string
	for _, dir := range goalRowScanDirs {
		rootDir := filepath.Join(root, dir)
		info, statErr := os.Stat(rootDir)
		if statErr != nil || !info.IsDir() {
			continue
		}
		_ = filepath.Walk(rootDir, func(path string, walkInfo os.FileInfo, walkErr error) error {
			if walkErr != nil || walkInfo.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			scanned++
			body, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			for _, phrase := range goalRowRetracted {
				if strings.Contains(string(body), phrase) {
					offenders = append(offenders,
						fmt.Sprintf("%s carries the retracted reading %s", rel, pyRepr(phrase)))
				}
			}
			return nil
		})
	}
	return scanned, offenders
}

// pyRepr renders s the way Python's repr does for a plain string: double-quoted
// when it contains a single quote and no double quote, single-quoted otherwise.
// It exists so the failure messages match the Python scripts' output exactly.
func pyRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		return "\"" + s + "\""
	}
	return "'" + s + "'"
}
