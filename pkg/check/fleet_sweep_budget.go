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
	// fleetSweepBudgetReader is the one file allowed to name the script and carry the
	// clause. The sweep reader is where the bound is consulted, because that is the leg
	// whose duration the share bounds -- the round delegate only measures it.
	fleetSweepBudgetReader = "agents/fleet-sweep-reader.md"

	// fleetSweepBudgetScript is the script's name, as the clause must call it.
	fleetSweepBudgetScript = "fleet-sweep-budget.py"

	// fleetSweepBudgetMinMentions is the call plus the single-home reference.
	fleetSweepBudgetMinMentions = 2

	// fleetSweepBudgetPass is the pass the verdict read must precede. The classification
	// pass is the one that costs minutes, so a bound stated after it guards nothing.
	fleetSweepBudgetPass = "Classify (Step 3)"
)

// fleetSweepBudgetBranches are every branch of the script's contract the clause must keep
// naming.
var fleetSweepBudgetBranches = []string{"CONTINUE", "TERMINAL:", "REFUSED"}

// fleetSweepBudgetBound matches the script's own `DEFAULT_SWEEP_SHARE_PERCENT = <n>` line.
var fleetSweepBudgetBound = regexp.MustCompile(`(?m)^DEFAULT_SWEEP_SHARE_PERCENT = (\d+)$`)

// runFleetSweepBudget keeps the fleet sweep's share bound in one home. It reads what the
// files say: a clause that names the script and sweeps anyway passes here and fails at
// runtime, which is the behavioural half `scripts/tests/test_fleet_sweep_budget.py` covers.
//
// ⚠️ The share is a PERCENTAGE of the round's own limit, never an absolute. The limit is
// `period + SLACK`, which follows the manager's observed cadence, so an absolute cap
// tuned at one cadence starves the sweep at a longer one and the drive leg at a shorter
// one. Assertion (e) is what keeps that shape: the value has one home in the script and
// must not appear in the prose, where a reader cannot tell a copy from the real one.
func runFleetSweepBudget(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, fleetSweepBudgetReader))
	if err != nil {
		fmt.Fprintln(stderr, "check-fleet-sweep-budget: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the sweep leg has no body to check\n",
			fleetSweepBudgetReader)
		return 1
	}
	body := string(data)

	var failures []string

	// (a) the callee exists. Checked BEFORE the mention count, because a name is exactly
	// what the mention count cannot tell from a working call.
	script := filepath.Join(root, "scripts", fleetSweepBudgetScript)
	scriptExists := true
	if _, statErr := os.Stat(script); statErr != nil {
		scriptExists = false
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but scripts/%s does not exist -- the leg would run a command "+
				"that is not there, and the mention count below would still be green",
			fleetSweepBudgetReader, fleetSweepBudgetScript, fleetSweepBudgetScript))
	}

	// (b) the script is actually wired in.
	mentions := strings.Count(body, fleetSweepBudgetScript)
	if mentions < fleetSweepBudgetMinMentions {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` %d time(s), fewer than the %d a call and a single-home "+
				"reference need -- the bound is being enforced some other way",
			fleetSweepBudgetReader, fleetSweepBudgetScript, mentions,
			fleetSweepBudgetMinMentions))
	}

	// (c) the verdict read comes first. A bound stated after its pass guards nothing.
	scriptAt := strings.Index(body, fleetSweepBudgetScript)
	passAt := strings.Index(body, fleetSweepBudgetPass)
	if scriptAt == -1 || passAt == -1 {
		failures = append(failures, fmt.Sprintf(
			"%s does not carry both `%s` and `%s`, so the ordering of the verdict read "+
				"against the pass cannot be established",
			fleetSweepBudgetReader, fleetSweepBudgetScript, fleetSweepBudgetPass))
	} else if scriptAt > passAt {
		failures = append(failures, fmt.Sprintf(
			"%s runs `%s` BEFORE it names `%s` -- a bound the leg reads only after the "+
				"pass it is meant to guard is prose, not a bound",
			fleetSweepBudgetReader, fleetSweepBudgetPass, fleetSweepBudgetScript))
	}

	// (d) all three branches survive in the prose.
	for _, token := range fleetSweepBudgetBranches {
		if !strings.Contains(body, token) {
			failures = append(failures, fmt.Sprintf(
				"%s no longer names the `%s` branch of the bound -- a clause that keeps "+
					"only the happy path has dropped the stop it exists for",
				fleetSweepBudgetReader, token))
		}
	}

	// (e) the value is not restated. The constant's NAME may appear; its number may not.
	// Fails CLOSED: a script whose constant cannot be read is a broken single-home rule,
	// not a free pass -- otherwise a reformatted constant silently disables this assertion.
	//
	// ⚠️ **Matched as a standalone number, never a bare substring.** `strings.Contains`
	// on the value alone fires on `160` when the constant is `60`, which is a false red on
	// a prose line that never restated the bound.
	value := ""
	if scriptExists {
		if raw, readErr := os.ReadFile(script); readErr == nil {
			if match := fleetSweepBudgetBound.FindStringSubmatch(string(raw)); match != nil {
				value = match[1]
			}
		}
	}
	if scriptExists && value == "" {
		failures = append(failures, fmt.Sprintf(
			"scripts/%s exists but no `DEFAULT_SWEEP_SHARE_PERCENT = <n>` line could be "+
				"read -- assertion (e) fails closed rather than passing with nothing to compare",
			fleetSweepBudgetScript))
	} else if value != "" {
		token := regexp.MustCompile(`(^|[^0-9])` + regexp.QuoteMeta(value) + `([^0-9]|$)`)
		if token.MatchString(body) {
			failures = append(failures, fmt.Sprintf(
				"the share's value `%s` appears in %s -- it has one home, the "+
					"`DEFAULT_SWEEP_SHARE_PERCENT` constant in scripts/%s, and a second copy is "+
					"one a `grep` cannot tell from a real one",
				value, fleetSweepBudgetReader, fleetSweepBudgetScript))
		}
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-fleet-sweep-budget: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"fleet-sweep-budget ok: scripts/%s exists, %s names it %d time(s) before `%s`, all "+
			"%d branch tokens survive, and the share's value is stated nowhere in the prose\n",
		fleetSweepBudgetScript, fleetSweepBudgetReader, mentions, fleetSweepBudgetPass,
		len(fleetSweepBudgetBranches))
	return 0
}
