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

// roundGateStep is the step file whose hand-back gate invocation is checked.
const roundGateStep = "commands/steps/round-dispatch.md"

// roundGateGate is the script the step must invoke unpiped, capturing its exit
// code on the next line.
const roundGateGate = "check-handback-size.py"

// roundGateCapture matches the `gate_rc=$?` capture line.
var roundGateCapture = regexp.MustCompile(`^\s*gate_rc=\$\?\s*$`)

// runRoundGateExitCode ports check-round-gate-exit-code.py: the round's
// hand-back gate must be exit-code-faithful — invoked unpiped, with its exit
// code captured on the very next line.
func runRoundGateExitCode(root string, _ []string, stdout, stderr io.Writer) int {
	path := filepath.Join(root, roundGateStep)
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "round-gate-exit-code FAILED: %s: missing\n", roundGateStep)
		return 1
	}
	problems := roundGateProblems(string(data))
	if len(problems) > 0 {
		fmt.Fprintln(stderr, "round-gate-exit-code FAILED:")
		for _, p := range problems {
			fmt.Fprintf(stderr, "  - %s\n", p)
		}
		return 1
	}
	fmt.Fprintln(stdout, "round-gate-exit-code ok: the gate is unpiped and its exit code is captured")
	return 0
}

// roundGateProblems returns the gate's violations in the step body, or an empty
// slice when the invocation is exit-code-faithful.
func roundGateProblems(text string) []string {
	lines := logicalLines(text)
	var problems []string
	var indices []int
	for i, line := range lines {
		if strings.Contains(line, roundGateGate) {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return []string{
			fmt.Sprintf("%s: no `%s` invocation — the round's gate is gone. "+
				"A deleted gate is not a passing gate.", roundGateStep, roundGateGate),
		}
	}
	for _, i := range indices {
		cmd := lines[i]
		if strings.Contains(cmd, "|") {
			problems = append(problems, fmt.Sprintf(
				"line %d: the gate is piped before its exit code is read — "+
					"`$?` would report the pipe's last stage, not %s. "+
					"Run it unpiped and capture `gate_rc=$?` on the next line.", i+1, roundGateGate))
			continue
		}
		if i+1 >= len(lines) || !roundGateCapture.MatchString(lines[i+1]) {
			problems = append(problems, fmt.Sprintf(
				"line %d: no `gate_rc=$?` on the line after the invocation — "+
					"the exit code is not captured, so the call site cannot branch on it.", i+1))
		}
	}
	return problems
}

// logicalLines joins backslash-continued lines into single logical commands,
// preserving order — the shape the Python `logical_lines` builds.
func logicalLines(text string) []string {
	var out []string
	buf := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " \t\r\n\v\f")
		if strings.HasSuffix(line, "\\") {
			buf += line[:len(line)-1] + " "
			continue
		}
		out = append(out, buf+line)
		buf = ""
	}
	if buf != "" {
		out = append(out, buf)
	}
	return out
}
