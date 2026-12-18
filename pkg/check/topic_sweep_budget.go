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
	// topicSweepBudgetAct is the one file allowed to name the command and carry the clause.
	topicSweepBudgetAct = "agents/topic-drive-act.md"

	// topicSweepBudgetScript is the command the leg must name. It is the Go form now, so
	// the clause tracks what the leg actually runs rather than a deleted script path.
	topicSweepBudgetScript = "check topic-sweep-budget"

	// topicSweepBudgetValueHome is where the bound's value now lives: a source location,
	// not a command. The Python constant moved into the Go file, so the clause's single-home
	// pointer has to name the Go constant.
	topicSweepBudgetValueHome = "the topicSweepBudgetDefaultSeconds constant in pkg/check/topic_sweep_budget_value.go"

	// topicSweepBudgetMinMentions is the call plus the constant's single-home reference.
	topicSweepBudgetMinMentions = 2

	// topicSweepBudgetDispatch is the dispatch the bound must precede.
	topicSweepBudgetDispatch = "supervisor:goal-sweep-reader"

	// topicSweepBudgetBoundValue is the bound's value, which must live in the Go constant
	// alone and never in the prose.
	topicSweepBudgetBoundValue = "600"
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

// runTopicSweepBudget keeps the topic act leg's sweep bound in one home. A `--value`
// invocation computes the bound's verdict; a bare invocation asserts the leg's prose.
func runTopicSweepBudget(root string, args []string, stdout, stderr io.Writer) int {
	// One key, two behaviours: `--value` computes the bound's verdict, a bare invocation
	// asserts the leg's prose. The two Python scripts existed only because Python had no
	// dispatch, so merging them here is what keeps one key per behaviour.
	if rest, isValue := topicSweepBudgetSplitValue(args); isValue {
		return topicSweepBudgetValue(rest, stdout, stderr)
	}

	data, err := os.ReadFile(filepath.Join(root, topicSweepBudgetAct))
	if err != nil {
		fmt.Fprintln(stderr, "check-topic-sweep-budget: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the act leg has no body to check\n", topicSweepBudgetAct)
		return 1
	}
	body := string(data)

	var failures []string

	// (a) the callee is the Go command, not a script path. The port merged the bound into
	// the `check` key, so a leg still naming `topic-sweep-budget.py` would run a file that
	// no longer exists -- and the mention count below would still be green.
	if _, statErr := os.Stat(filepath.Join(root, "scripts", "topic-sweep-budget.py")); statErr == nil {
		failures = append(failures, fmt.Sprintf(
			"%s still runs the Python tool -- the bound moved into `%s --value`, and a leg "+
				"naming the script would run a second implementation",
			topicSweepBudgetAct, topicSweepBudgetScript))
	}

	// (b) the command is actually wired in.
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
	if strings.Contains(body, topicSweepBudgetBoundValue) {
		failures = append(failures, fmt.Sprintf(
			"the bound's value `%s` appears in %s -- it has one home, %s, and a second copy "+
				"is one a `grep` cannot tell from a real one",
			topicSweepBudgetBoundValue, topicSweepBudgetAct, topicSweepBudgetValueHome))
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
		"topic-sweep-budget ok: `%s --value` is the bound's one home, %s names it %d time(s) "+
			"before the dispatch, all %d branch tokens survive, it passes --dispatch-seconds, "+
			"its output carries overshoot=/last-dispatch=, and the bound's value is stated "+
			"nowhere in the prose\n",
		topicSweepBudgetScript, topicSweepBudgetAct, mentions, len(topicSweepBudgetBranches))
	return 0
}
