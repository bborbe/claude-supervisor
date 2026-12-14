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

// saveOutputCallSites are the four files that carry a manager-predispatch --save
// call site: the topic-tier sweep, the goal-tier sweep, the goal-status snapshot
// (which shares the goal-tier block), and the topic act leg's per-goal save.
var saveOutputCallSites = []string{
	"commands/steps/topic-sweep.md",
	"commands/steps/goal-sweep.md",
	"commands/goal-status.md",
	"agents/topic-drive-act.md",
}

// saveOutputGoalClause is the warning line the goal-tier sweep and goal-status
// share verbatim. They carry the same block, so a fix applied to one must reach
// the other.
const saveOutputGoalClause = "Never pipe this call through"

// saveOutputGoalFiles are the two files that carry that shared block.
var saveOutputGoalFiles = []string{
	"commands/steps/goal-sweep.md",
	"commands/goal-status.md",
}

// runSaveOutput ports check-save-output: every --save call site must keep the
// script's output and exit code. `| tail -1` discards the SAVED line — it is not
// the last line, the provenance lines follow it — and replaces the script's exit
// code with tail's 0, so a failed save reads as a silent success and the round's
// transcript carries neither the SAVED result nor the exit code.
func runSaveOutput(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	for _, rel := range saveOutputCallSites {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			failures = append(failures, fmt.Sprintf(
				"%s does not exist -- a save call site cannot be checked", rel))
			continue
		}
		body := string(data)
		commands := saveCommands(body)
		if len(commands) == 0 {
			failures = append(failures, fmt.Sprintf(
				"%s carries no `manager-predispatch.py ... --save` command -- the save call "+
					"site has no single home to check", rel))
			continue
		}
		for _, cmd := range commands {
			if strings.Contains(cmd.text, "|") {
				failures = append(failures, fmt.Sprintf(
					"%s:%d pipes the save command (`%s`) -- a pipe drops the SAVED line and "+
						"the script's exit code, so a failed save reads as a silent success",
					rel, cmd.line, cmd.text))
			}
			if !strings.Contains(cmd.text, "< /dev/null") {
				failures = append(failures, fmt.Sprintf(
					"%s:%d save command does not close stdin with `< /dev/null` -- an open "+
						"stdin is abandoned after 5 s and exits 3", rel, cmd.line))
			}
		}
		if !strings.Contains(body, `echo "SAVE_EXIT=$?"`) {
			failures = append(failures, fmt.Sprintf(
				"%s never echoes `SAVE_EXIT=$?` after the save -- the round's transcript "+
					"cannot show the script's exit code", rel))
		}
		if !strings.Contains(body, "SAVED digest differs") {
			failures = append(failures, fmt.Sprintf(
				"%s does not name the `SAVED digest differs` line -- the round has no "+
					"evidence shape to quote", rel))
		}
		if !strings.Contains(body, "tail -1") {
			failures = append(failures, fmt.Sprintf(
				"%s does not forbid the `tail -1` discard -- a leg can reintroduce the pipe "+
					"without a warning to read", rel))
		}
	}

	if failure := saveOutputGoalClauseFailure(root); failure != "" {
		failures = append(failures, failure)
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-save-output: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"save-output ok: %d save call sites run unpiped with `SAVE_EXIT=$?`, name "+
			"`SAVED digest differs` and forbid `tail -1`, and the %d goal-tier clauses agree\n",
		len(saveOutputCallSites), len(saveOutputGoalFiles))
	return 0
}

// saveCommand is one logical command line containing both the script name and
// `--save`, with backslash continuations joined and the 1-based start line kept.
type saveCommand struct {
	text string
	line int
}

// saveCommands returns every logical command line in body that invokes
// manager-predispatch.py with --save. Continuations are joined so a multi-line
// command is read as one command.
func saveCommands(body string) []saveCommand {
	lines := strings.Split(body, "\n")
	var found []saveCommand
	for i := 0; i < len(lines); i++ {
		start := i
		var parts []string
		j := i
		for ; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if rest, ok := strings.CutSuffix(trimmed, "\\"); ok {
				parts = append(parts, rest)
				continue
			}
			parts = append(parts, trimmed)
			break
		}
		joined := strings.Join(parts, " ")
		// A prose mention writes the flag as `--save` (backtick-wrapped); the command
		// itself carries `--save` bare, so the backtick form is not a call site.
		if strings.Contains(joined, "manager-predispatch.py") &&
			strings.Contains(joined, "--save") &&
			!strings.Contains(joined, "`--save`") {
			found = append(found, saveCommand{text: joined, line: start + 1})
		}
		i = j
	}
	return found
}

// saveOutputGoalClauseFailure checks the shared goal-tier warning is carried
// byte-identically by both goal-tier call sites, the same way the bucket clause
// is guarded.
func saveOutputGoalClauseFailure(root string) string {
	var ref string
	var refName string
	for _, rel := range saveOutputGoalFiles {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return fmt.Sprintf("%s does not exist -- the shared goal-tier save clause cannot be checked", rel)
		}
		line := ""
		for raw := range strings.SplitSeq(string(data), "\n") {
			trimmed := strings.TrimSpace(raw)
			if strings.Contains(trimmed, saveOutputGoalClause) {
				line = trimmed
				break
			}
		}
		if line == "" {
			return fmt.Sprintf(
				"%s carries no `%s` clause -- the goal-tier save output guard is missing",
				rel, saveOutputGoalClause)
		}
		if ref == "" {
			ref, refName = line, rel
			continue
		}
		if line != ref {
			return fmt.Sprintf(
				"%s and %s disagree on the save output clause -- the shared block must be "+
					"byte-identical in both call sites", refName, rel)
		}
	}
	return ""
}
