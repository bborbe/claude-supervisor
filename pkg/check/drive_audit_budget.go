// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// driveAuditBudgetDrive is the one file allowed to name the script and carry the clause.
	driveAuditBudgetDrive = "agents/goal-drive.md"

	// driveAuditBudgetScript is the script's name, as the clause must call it.
	driveAuditBudgetScript = "drive-audit-budget.py"

	// driveAuditBudgetMinMentions is the call plus the constant's single-home reference.
	driveAuditBudgetMinMentions = 2

	// driveAuditBudgetBoundValue is the bound's value, which must live in the script alone.
	driveAuditBudgetBoundValue = "900"

	// driveAuditBudgetProhibition is the clause (1) sentence that makes a wall clock legal
	// where a row cap is not.
	driveAuditBudgetProhibition = "there is no per-tick cap in this clause"
)

// driveAuditBudgetBranches are every branch of the script's contract the clause must keep
// naming.
var driveAuditBudgetBranches = []string{"CONTINUE", "TERMINAL:", "REFUSED"}

// runDriveAuditBudget keeps the drive leg's audit bound in one home. It reads what the
// files say: a clause that names the script and dispatches anyway passes here and fails at
// runtime, which is the behavioural half the script's own tests cover.
func runDriveAuditBudget(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string

	data, err := os.ReadFile(filepath.Join(root, driveAuditBudgetDrive))
	if err != nil {
		fmt.Fprintln(stderr, "check-drive-audit-budget: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the drive leg has no body to check\n", driveAuditBudgetDrive)
		return 1
	}
	body := string(data)

	// (a) the callee exists. Checked BEFORE the mention count, because a name is exactly
	// what the mention count cannot tell from a working call.
	if _, statErr := os.Stat(filepath.Join(root, "scripts", driveAuditBudgetScript)); statErr != nil {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but scripts/%s does not exist -- the leg would run a command "+
				"that is not there, and the mention count below would still be green",
			driveAuditBudgetDrive, driveAuditBudgetScript, driveAuditBudgetScript))
	}

	// (b) the script is actually wired in.
	mentions := strings.Count(body, driveAuditBudgetScript)
	if mentions < driveAuditBudgetMinMentions {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` %d time(s), fewer than the %d a call and a single-home "+
				"reference need -- the bound is being enforced some other way",
			driveAuditBudgetDrive, driveAuditBudgetScript, mentions, driveAuditBudgetMinMentions))
	}

	// (c) all three branches survive in the prose.
	for _, token := range driveAuditBudgetBranches {
		if !strings.Contains(body, token) {
			failures = append(failures, fmt.Sprintf(
				"%s no longer names the `%s` branch of the bound -- a clause that keeps "+
					"only the happy path has dropped the stop it exists for",
				driveAuditBudgetDrive, token))
		}
	}

	// (d) the value is not restated. The constant's NAME may appear; its number may not.
	if strings.Contains(body, driveAuditBudgetBoundValue) {
		failures = append(failures, fmt.Sprintf(
			"the bound's value `%s` appears in %s -- it has one home, the "+
				"`DEFAULT_BUDGET_SECONDS` constant in scripts/%s, and a second copy is one a "+
				"`grep` cannot tell from a real one",
			driveAuditBudgetBoundValue, driveAuditBudgetDrive, driveAuditBudgetScript))
	}

	// (e) the prohibition that makes the bound legal is still stated.
	if !strings.Contains(body, driveAuditBudgetProhibition) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer carries clause (1)'s row-cap prohibition (%q) -- the bound is "+
				"legal only BECAUSE it is a wall clock and not a row cap, so removing the "+
				"prohibition removes the distinction it rests on",
			driveAuditBudgetDrive, driveAuditBudgetProhibition))
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-drive-audit-budget: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"drive-audit-budget ok: scripts/%s exists, %s names it %d time(s), all %d branch "+
			"tokens survive, the bound's value is stated nowhere in the prose, and clause "+
			"(1)'s row-cap prohibition is intact\n",
		driveAuditBudgetScript, driveAuditBudgetDrive, mentions, len(driveAuditBudgetBranches))
	return 0
}
