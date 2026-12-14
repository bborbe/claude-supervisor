// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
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

// phasePreconditionAdmits is FlagAdmits over the typed projection.
//
// vault-api already applied the kind's own truthiness rule when it decoded `flag`
// to a bool, so only the provenance half is left to decide here — the same
// `OpeningActors` set FlagAdmits uses, so a goal and a task cannot disagree about
// who may open them.
func phasePreconditionAdmits(flag bool, flagSetBy string) bool {
	return flag && slices.Contains(OpeningActors, flagSetBy)
}

// PhasePreconditionVerdict returns the verdict and phase for one subject row as
// vault-api serves it. A nil row is an unreadable or absent page.
func PhasePreconditionVerdict(row *VaultAPIRow, branch string) (string, string) {
	if row == nil {
		return PhasePreconditionRefuse, ""
	}
	phase := strings.ToLower(strings.TrimSpace(row.Phase))
	if phase == "execution" {
		return PhasePreconditionArm, phase
	}
	if phasePreconditionGateablePhases[phase] && phasePreconditionAdmits(row.Flag, row.FlagSetBy) {
		return PhasePreconditionRunGate, phase
	}
	return PhasePreconditionRefuse, phase
}

// RunPhasePrecondition is the CLI: one line on stdout, exit 0 on every verdict, 2 on a
// usage error.
func RunPhasePrecondition(
	ctx context.Context,
	lister VaultScopedTaskLister,
	vaultLister VaultLister,
	page, branch string,
	out, errOut io.Writer,
) int {
	gate, known := phasePreconditionGates[branch]
	if !known {
		fmt.Fprintln(errOut, "phase-precondition: --branch must be goal or topic")
		return 2
	}
	row := phasePreconditionRow(ctx, lister, vaultLister, page, branch)
	result, phase := PhasePreconditionVerdict(row, branch)
	shown := phase
	if shown == "" {
		shown = "none"
	}
	fmt.Fprintf(out, "verdict=%s phase=%s gate=%s\n", result, shown, gate)
	return 0
}

// phasePreconditionRow resolves a page path to its row through vault-api.
//
// A nil return is the unreadable/absent page the verdict already refuses: an
// unresolvable vault, an outage, or a page the index does not hold all read as
// "cannot tell", which is a refusal, never an arm.
func phasePreconditionRow(
	ctx context.Context,
	lister VaultScopedTaskLister,
	vaultLister VaultLister,
	page, branch string,
) *VaultAPIRow {
	vault, err := VaultForPath(ctx, vaultLister, page)
	if err != nil {
		return nil
	}
	rows, err := lister.ListVault(ctx, branch, vault.Name)
	if err != nil {
		return nil
	}
	// vault-api serves a row's `path` relative to its vault root, so the join is
	// what makes the comparison against the caller's absolute page path valid.
	resolvedPage := resolveVaultPath(page)
	for index := range rows {
		if resolveVaultPath(filepath.Join(vault.Path, rows[index].Path)) == resolvedPage {
			return &rows[index]
		}
	}
	return nil
}
