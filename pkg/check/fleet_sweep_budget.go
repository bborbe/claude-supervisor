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
	// fleetSweepBudgetReader is the one file allowed to name the helper and carry the
	// clause. The sweep reader is where the bound is consulted, because that is the leg
	// whose duration the share bounds -- the round delegate only measures it.
	fleetSweepBudgetReader = "agents/fleet-sweep-reader.md"

	// fleetSweepBudgetScript is the helper's name, as the clause must call it.
	fleetSweepBudgetScript = "fleet-sweep-budget"

	// fleetSweepBudgetEntry is the file that registers the `claude-wrapper
	// fleet-sweep-budget` subcommand -- the callee whose existence assertion (a) checks.
	fleetSweepBudgetEntry = "main_subcmd_fleet_sweep_budget.go"

	// fleetSweepBudgetSource carries the share's one constant.
	fleetSweepBudgetSource = "pkg/fleetsweepbudget/fleetsweepbudget.go"

	// fleetSweepBudgetMinMentions is the call plus the single-home reference.
	fleetSweepBudgetMinMentions = 2

	// fleetSweepBudgetPass is the pass the verdict read must precede. The classification
	// pass is the one that costs minutes, so a bound stated after it guards nothing.
	fleetSweepBudgetPass = "Classify (Step 3)"
)

// fleetSweepBudgetBranches are every branch of the helper's contract the clause must keep
// naming.
var fleetSweepBudgetBranches = []string{"CONTINUE", "TERMINAL:", "REFUSED"}

// fleetSweepBudgetBound matches the Go constant's own declaration line.
var fleetSweepBudgetBound = regexp.MustCompile(`(?m)^const DefaultSweepSharePercent = (\d+)$`)

// runFleetSweepBudget keeps the fleet sweep's share bound in one home. It reads what the
// files say: a clause that names the helper and sweeps anyway passes here and fails at
// runtime, which is the behavioural half `pkg/fleetsweepbudget/fleetsweepbudget_test.go`
// covers.
//
// ⚠️ The share is a PERCENTAGE of the round's own limit, never an absolute. The limit is
// `period + SLACK`, which follows the manager's observed cadence, so an absolute cap
// tuned at one cadence starves the sweep at a longer one and the drive leg at a shorter
// one. Assertion (e) is what keeps that shape: the value has one home in the Go constant
// and must not appear in the prose, where a reader cannot tell a copy from the real one.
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

	// (a) the callee exists and is wired in. Checked BEFORE the mention count, because a
	// name is exactly what the mention count cannot tell from a working call.
	entry := filepath.Join(root, fleetSweepBudgetEntry)
	scriptExists := true
	entryRaw, entryErr := os.ReadFile(entry)
	if entryErr != nil || !strings.Contains(string(entryRaw), `registerSubcommand("`+fleetSweepBudgetScript+`"`) {
		scriptExists = false
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but %s does not register that subcommand -- the leg would run "+
				"a command that is not there, and the mention count below would still be green",
			fleetSweepBudgetReader, fleetSweepBudgetScript, fleetSweepBudgetEntry))
	}

	// (b) the helper is actually named in the clause.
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
	// Fails CLOSED: a source whose constant cannot be read is a broken single-home rule,
	// not a free pass -- otherwise a reformatted constant silently disables this assertion.
	//
	// ⚠️ **Matched as a standalone number, never a bare substring.** `strings.Contains`
	// on the value alone fires on `160` when the constant is `60`, which is a false red on
	// a prose line that never restated the bound.
	value := ""
	if scriptExists {
		if raw, readErr := os.ReadFile(filepath.Join(root, fleetSweepBudgetSource)); readErr == nil {
			if match := fleetSweepBudgetBound.FindStringSubmatch(string(raw)); match != nil {
				value = match[1]
			}
		}
	}
	if scriptExists && value == "" {
		failures = append(failures, fmt.Sprintf(
			"%s exists but no `const DefaultSweepSharePercent = <n>` line could be "+
				"read -- assertion (e) fails closed rather than passing with nothing to compare",
			fleetSweepBudgetSource))
	} else if value != "" {
		token := regexp.MustCompile(`(^|[^0-9])` + regexp.QuoteMeta(value) + `([^0-9]|$)`)
		if token.MatchString(body) {
			failures = append(failures, fmt.Sprintf(
				"the share's value `%s` appears in %s -- it has one home, the "+
					"`DefaultSweepSharePercent` constant in %s, and a second copy is "+
					"one a `grep` cannot tell from a real one",
				value, fleetSweepBudgetReader, fleetSweepBudgetSource))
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
		"fleet-sweep-budget ok: %s registers the subcommand, %s names it %d time(s) before `%s`, all "+
			"%d branch tokens survive, and the share's value is stated nowhere in the prose\n",
		fleetSweepBudgetEntry, fleetSweepBudgetReader, mentions, fleetSweepBudgetPass,
		len(fleetSweepBudgetBranches))
	return 0
}
