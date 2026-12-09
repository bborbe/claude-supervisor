// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// The phase precondition's verdict for ONE subject page — `arm`, `run-gate` or
// `refuse`. A faithful port of `scripts/phase-precondition.py`.
//
// `docs/subject-resolution.md` § The phase precondition is the rule; this is its
// decision, so the four places that apply it read one verdict instead of re-deriving
// it in prose.
//
//	arm       the page reads `phase: execution` — arm the loop.
//	run-gate  the page is OPERATOR-FLAGGED and reads `phase: todo` or `phase: planning`
//	          — the flag is the operator's approval, so the manager runs the level's
//	          gate itself and re-reads this verdict.
//	refuse    anything else — an unflagged, agent-flagged or unattributed subject below
//	          `execution`, an absent `phase:`, a terminal phase, or an unreadable page.
//
// ⚠️ An absent `phase:` is a refusal even for a flagged subject: the gate itself
// refuses an unentered page, so running it would only print its own refusal one hop
// later.

const (
	// PhasePreconditionArm means the loop may run.
	PhasePreconditionArm = "arm"
	// PhasePreconditionRunGate means the manager runs the level's gate first.
	PhasePreconditionRunGate = "run-gate"
	// PhasePreconditionRefuse means the loop stands down.
	PhasePreconditionRefuse = "refuse"
)

// phasePreconditionGates is the gate command per branch.
var phasePreconditionGates = map[string]string{
	"goal":  "/vault-cli:execute-goal",
	"topic": "/vault-cli:execute-topic",
}

// phasePreconditionGateablePhases are the phases an operator flag lifts.
var phasePreconditionGateablePhases = map[string]bool{"todo": true, "planning": true}

// phasePreconditionScalarLine is `^phase:[ \t]*(.*)$`.
var phasePreconditionScalarLine = regexp.MustCompile(`(?m)^phase:[ \t]*(.*)$`)

// phasePreconditionInlineNote is a YAML inline comment.
var phasePreconditionInlineNote = regexp.MustCompile(`\s+#.*$`)

// PhasePreconditionFrontmatter returns the first `---` block with CR stripped off every
// line, or nil when there is none.
func PhasePreconditionFrontmatter(text string) *string {
	lines := strings.Split(text, "\n")
	for index := range lines {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil
	}
	for index := 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == "---" {
			block := strings.Join(lines[1:index], "\n")
			return &block
		}
	}
	return nil
}

// PhasePreconditionScalar reads one frontmatter scalar with quotes stripped, or "" when
// the key is absent.
func PhasePreconditionScalar(block, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := phasePreconditionInlineNote.ReplaceAllString(match[1], "")
	return strings.Trim(strings.TrimSpace(value), `"'`)
}

// PhasePreconditionVerdict returns the verdict and phase for one frontmatter block on
// branch (`goal` | `topic`). A nil block is an unreadable or absent page.
func PhasePreconditionVerdict(block *string, branch string) (string, string) {
	if block == nil {
		return PhasePreconditionRefuse, ""
	}
	phase := strings.ToLower(strings.TrimSpace(PhasePreconditionScalar(*block, "phase")))
	if phase == "execution" {
		return PhasePreconditionArm, phase
	}
	if phasePreconditionGateablePhases[phase] && FlagAdmits(*block, branch) {
		return PhasePreconditionRunGate, phase
	}
	return PhasePreconditionRefuse, phase
}

// RunPhasePrecondition is the CLI: one line on stdout, exit 0 on every verdict, 2 on a
// usage error.
func RunPhasePrecondition(page, branch string, out, errOut io.Writer) int {
	gate, known := phasePreconditionGates[branch]
	if !known {
		fmt.Fprintln(errOut, "phase-precondition: --branch must be goal or topic")
		return 2
	}
	body, err := os.ReadFile(page)
	var block *string
	if err == nil {
		block = PhasePreconditionFrontmatter(string(body))
	}
	result, phase := PhasePreconditionVerdict(block, branch)
	shown := phase
	if shown == "" {
		shown = "none"
	}
	fmt.Fprintf(out, "verdict=%s phase=%s gate=%s\n", result, shown, gate)
	return 0
}
