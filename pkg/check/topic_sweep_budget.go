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
	// topicSweepBudgetAct is the one file allowed to name the script and carry the clause.
	topicSweepBudgetAct = "agents/topic-drive-act.md"

	// topicSweepBudgetScript is the script's name, as the clause must call it.
	topicSweepBudgetScript = "topic-sweep-budget.py"

	// topicSweepBudgetMinMentions is the call plus the constant's single-home reference.
	topicSweepBudgetMinMentions = 2

	// topicSweepBudgetDispatch is the dispatch the bound must precede.
	topicSweepBudgetDispatch = "supervisor:goal-sweep-reader"
)

// topicSweepBudgetBranches are every branch of the script's contract the clause must keep
// naming.
var topicSweepBudgetBranches = []string{"CONTINUE", "TERMINAL:", "REFUSED"}

// topicSweepBudgetHeaders are the output-format headers the round report reads.
var topicSweepBudgetHeaders = [][2]string{
	{"Sweep\n", "the dispatched count and the verbatim verdict line"},
	{"Not swept (budget)\n", "every goal left past the bound"},
}

// topicSweepBudgetTokens are the numbers a criterion quotes from the round report.
var topicSweepBudgetTokens = [][2]string{
	{"overshoot=", "the overshoot"},
	{"last-dispatch=", "the last dispatch's duration"},
}

// topicSweepBudgetBound matches the script's own `DEFAULT_BUDGET_SECONDS = <n>` line.
var topicSweepBudgetBound = regexp.MustCompile(`(?m)^DEFAULT_BUDGET_SECONDS = (\d+)$`)

// runTopicSweepBudget keeps the topic act leg's sweep bound in one home. It reads what the
// files say: a clause that names the script and dispatches anyway passes here and fails at
// runtime, which is the behavioural half `scripts/tests/test_topic_sweep_budget.py` covers.
func runTopicSweepBudget(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, topicSweepBudgetAct))
	if err != nil {
		fmt.Fprintln(stderr, "check-topic-sweep-budget: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the act leg has no body to check\n", topicSweepBudgetAct)
		return 1
	}
	body := string(data)

	var failures []string

	// (a) the callee exists. Checked BEFORE the mention count, because a name is exactly
	// what the mention count cannot tell from a working call.
	script := filepath.Join(root, "scripts", topicSweepBudgetScript)
	scriptExists := true
	if _, statErr := os.Stat(script); statErr != nil {
		scriptExists = false
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but scripts/%s does not exist -- the leg would run a command "+
				"that is not there, and the mention count below would still be green",
			topicSweepBudgetAct, topicSweepBudgetScript, topicSweepBudgetScript))
	}

	// (b) the script is actually wired in.
	mentions := strings.Count(body, topicSweepBudgetScript)
	if mentions < topicSweepBudgetMinMentions {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` %d time(s), fewer than the %d a call and a single-home "+
				"reference need -- the bound is being enforced some other way",
			topicSweepBudgetAct, topicSweepBudgetScript, mentions, topicSweepBudgetMinMentions))
	}

	// (c) the verdict read comes first. A bound stated after its dispatch guards nothing.
	scriptAt := strings.Index(body, topicSweepBudgetScript)
	dispatchAt := strings.Index(body, topicSweepBudgetDispatch)
	if scriptAt == -1 || dispatchAt == -1 {
		failures = append(failures, fmt.Sprintf(
			"%s does not carry both `%s` and `%s`, so the ordering of the verdict read "+
				"against the dispatch cannot be established",
			topicSweepBudgetAct, topicSweepBudgetScript, topicSweepBudgetDispatch))
	} else if scriptAt > dispatchAt {
		failures = append(failures, fmt.Sprintf(
			"%s dispatches `%s` BEFORE it names `%s` -- a bound the leg reads only after "+
				"the dispatch it is meant to guard is prose, not a bound",
			topicSweepBudgetAct, topicSweepBudgetDispatch, topicSweepBudgetScript))
	}

	// (d) all three branches survive in the prose.
	for _, token := range topicSweepBudgetBranches {
		if !strings.Contains(body, token) {
			failures = append(failures, fmt.Sprintf(
				"%s no longer names the `%s` branch of the bound -- a clause that keeps "+
					"only the happy path has dropped the stop it exists for",
				topicSweepBudgetAct, token))
		}
	}

	// (e) the value is not restated. The constant's NAME may appear; its number may not.
	// Fails CLOSED: a script whose constant cannot be read is a broken single-home rule,
	// not a free pass -- otherwise a reformatted constant silently disables this assertion.
	value := ""
	if scriptExists {
		if raw, readErr := os.ReadFile(script); readErr == nil {
			if match := topicSweepBudgetBound.FindStringSubmatch(string(raw)); match != nil {
				value = match[1]
			}
		}
	}
	if scriptExists && value == "" {
		failures = append(failures, fmt.Sprintf(
			"scripts/%s exists but no `DEFAULT_BUDGET_SECONDS = <n>` line could be read -- "+
				"assertion (e) fails closed rather than passing with nothing to compare",
			topicSweepBudgetScript))
	} else if value != "" && strings.Contains(body, value) {
		failures = append(failures, fmt.Sprintf(
			"the bound's value `%s` appears in %s -- it has one home, the "+
				"`DEFAULT_BUDGET_SECONDS` constant in scripts/%s, and a second copy is one a "+
				"`grep` cannot tell from a real one",
			value, topicSweepBudgetAct, topicSweepBudgetScript))
	}

	// (f) the output format carries the sweep evidence. A criterion that asks the round
	// report for a dispatch count and a per-dispatch verdict line needs a producer.
	for _, header := range topicSweepBudgetHeaders {
		if !strings.Contains(body, header[0]) {
			failures = append(failures, fmt.Sprintf(
				"%s's output format no longer carries the `%s` header (%s) -- the round "+
					"report cannot show the bound was evaluated, and a criterion asking for "+
					"it has no producer",
				topicSweepBudgetAct, strings.TrimSpace(header[0]), header[1]))
		}
	}

	// (g) the clause passes the previous dispatch's measured duration. Without it the
	// bound is a check-before-dispatch again, and the overshoot is a whole dispatch.
	if !strings.Contains(body, "--dispatch-seconds") {
		failures = append(failures, fmt.Sprintf(
			"%s never passes `--dispatch-seconds` -- the bound is a check-before-dispatch "+
				"again, so the overshoot stays a whole dispatch (the defect the reservation "+
				"removes)",
			topicSweepBudgetAct))
	}

	// (h) the output format renders the numbers a criterion quotes.
	for _, token := range topicSweepBudgetTokens {
		if !strings.Contains(body, token[0]) {
			failures = append(failures, fmt.Sprintf(
				"%s's output format no longer carries `%s` (%s) -- the round report "+
					"cannot quote it, and a criterion asking for it has no producer",
				topicSweepBudgetAct, token[0], token[1]))
		}
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-topic-sweep-budget: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"topic-sweep-budget ok: scripts/%s exists, %s names it %d time(s) before the "+
			"dispatch, all %d branch tokens survive, it passes --dispatch-seconds, its output "+
			"carries overshoot=/last-dispatch=, and the bound's value is stated nowhere in "+
			"the prose\n",
		topicSweepBudgetScript, topicSweepBudgetAct, mentions, len(topicSweepBudgetBranches))
	return 0
}
