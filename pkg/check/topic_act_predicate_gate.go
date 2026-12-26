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
	// topicActGateAct is the one file that may carry the per-goal gate.
	topicActGateAct = "agents/topic-drive-act.md"

	// topicActGateScript is the command the gate must call.
	topicActGateScript = "claude-wrapper manager-predispatch"

	// topicActGateHome is the Go package that owns the subcommand, checked in place of
	// the deleted Python script.
	topicActGateHome = "pkg/managerpredispatch/run.go"

	// topicActGateMode is the mode the gate must run it in. A leg that calls the script
	// only for `--save` has the writer and not the reader, which is the defect this check
	// exists to keep out.
	topicActGateMode = "--predicate"

	// topicActGateDispatch is the dispatch the gate must precede.
	topicActGateDispatch = "supervisor:goal-sweep-reader"

	// topicActGateReportToken is what the round report prints for a gated goal. A criterion
	// that reads "zero goal-sweep-reader dispatches" needs a producer, and this is it.
	topicActGateReportToken = "gated"

	// topicActGateClauseStart and topicActGateClauseEnd bound the gate's own clause, so
	// assertion (e) reads the gate rather than any `--subject` in the file.
	topicActGateClauseStart = "**Gate — ask the frozen-tree predicate"
	topicActGateClauseEnd   = "**Tracked set**"
)

// topicActGateBranches are every branch the gate must name. The third is the fail-open
// arm: an unresolved verdict must never be read as permission to skip a sweep.
var topicActGateBranches = []string{"FROZEN", "NOT-FROZEN", "dispatch anyway"}

// runTopicActPredicateGate keeps the topic act leg's per-goal short-circuit in one home.
// It reads what the file says: the behavioural half — that a FROZEN verdict really does
// suppress the dispatch — is `scripts/tests/test_manager_predispatch.py`'s.
func runTopicActPredicateGate(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, topicActGateAct))
	if err != nil {
		fmt.Fprintln(stderr, "check-topic-act-predicate-gate: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the act leg has no body to check\n", topicActGateAct)
		return 1
	}
	body := string(data)

	var failures []string

	// (a) the callee exists. A name is exactly what a mention cannot tell from a call.
	home := filepath.Join(root, topicActGateHome)
	if _, statErr := os.Stat(home); statErr != nil {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but %s does not exist -- the leg would run a command "+
				"that is not there",
			topicActGateAct, topicActGateScript, topicActGateHome))
	}

	// (b) the gate mode is actually wired in. Naming the script alone is satisfied by the
	// `--save` call the leg already carries, so the mode is what has to appear.
	predicateAt := strings.Index(body, topicActGateMode)
	if predicateAt == -1 {
		failures = append(failures, fmt.Sprintf(
			"%s never passes `%s` -- the leg saves the digest it never reads, so an "+
				"unchanged goal is re-swept every tick",
			topicActGateAct, topicActGateMode))
	}

	// (c) the verdict read comes before the dispatch. A gate placed after the dispatch it
	// guards suppresses nothing.
	dispatchAt := strings.Index(body, topicActGateDispatch)
	if predicateAt != -1 && dispatchAt != -1 && predicateAt > dispatchAt {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` only AFTER it dispatches `%s` -- a gate the leg reads once the "+
				"sweep already ran is prose, not a gate",
			topicActGateAct, topicActGateMode, topicActGateDispatch))
	}

	// (d) every branch survives. A clause keeping only the FROZEN arm has dropped the
	// fail-open direction, which is the one that must never be dropped.
	for _, token := range topicActGateBranches {
		if !strings.Contains(body, token) {
			failures = append(failures, fmt.Sprintf(
				"%s no longer names the `%s` branch of the gate -- a clause that keeps only "+
					"one arm has dropped a direction the leg must handle",
				topicActGateAct, token))
		}
	}

	// (e) the gate is per goal, and the `--subject` it carries belongs to the gate clause
	// itself. A file-wide `--subject` proves nothing — the leg already passes one to
	// `--write-tracked` and `--save` — so the clause is sliced out and read on its own.
	// A round-wide switch would let one busy goal un-freeze every other goal's sweep.
	clause := ""
	if start := strings.Index(body, topicActGateClauseStart); start != -1 {
		rest := body[start:]
		if end := strings.Index(rest, topicActGateClauseEnd); end != -1 {
			clause = rest[:end]
		}
	}
	if clause == "" {
		failures = append(failures, fmt.Sprintf(
			"%s carries no `%s` … `%s` clause -- the gate has no single home to read",
			topicActGateAct, topicActGateClauseStart, topicActGateClauseEnd))
	} else if !strings.Contains(clause, "--subject") {
		failures = append(failures, fmt.Sprintf(
			"%s's gate clause names no `--subject` -- a round-wide switch lets one busy "+
				"goal un-freeze every other goal's sweep",
			topicActGateAct))
	}

	// (f) the report carries the evidence. A criterion reading "zero dispatches on a
	// gated goal" needs the report to distinguish a gated goal from a swept one.
	if !strings.Contains(body, topicActGateReportToken) {
		failures = append(failures, fmt.Sprintf(
			"%s's output format no longer carries `%s` -- the round report cannot show a "+
				"goal was skipped by the gate, and a criterion asking for it has no producer",
			topicActGateAct, topicActGateReportToken))
	}

	// (g) no age bound. A `FROZEN` goal never runs `--save`, so its record ages; any bound
	// therefore fires on the steady-state quiet goals the gate exists for and re-sweeps
	// them every interval. The complete digest (flag / flag_set_by / approved_at /
	// assignee) is what makes a permanent `FROZEN` safe — never a timer.
	if strings.Contains(body, "--max-age-seconds") {
		failures = append(failures, fmt.Sprintf(
			"%s's gate passes `--max-age-seconds` -- a FROZEN goal never runs `--save`, so "+
				"its record ages and the bound fires on exactly the quiet goals this gate "+
				"exists for, re-sweeping them every interval",
			topicActGateAct))
	}

	// (h) the gate never suppresses a due retry on an older wrapper. `agents/goal-drive.md`
	// carries two retries no digest input re-triggers — the 30-minute crash-loop
	// auto-resume and the repeated reap notice for a finished worker whose closer is still
	// OPEN. The predicate carries them as inputs only in a wrapper that answers the
	// `--retry-inputs` marker, so the gate clause must name that check: a `FROZEN` verdict
	// from a binary whose predicate lacks the retry inputs would silence a due retry.
	if !strings.Contains(clause, "--retry-inputs") {
		failures = append(failures, fmt.Sprintf(
			"%s's gate clause never names the `--retry-inputs` check -- a `FROZEN` verdict "+
				"from a wrapper whose predicate lacks the crash-loop auto-resume and the "+
				"repeated reap notice would silence a due retry",
			topicActGateAct))
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-topic-act-predicate-gate: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"topic-act-predicate-gate ok: %s exists, %s passes `%s` before the "+
			"`%s` dispatch, all %d branch tokens survive, the gate is per `--subject`, "+
			"it carries no age bound, it names the `retry-inputs` check, and the "+
			"report carries `%s`\n",
		topicActGateHome, topicActGateAct, topicActGateMode, topicActGateDispatch,
		len(topicActGateBranches), topicActGateReportToken)
	return 0
}
