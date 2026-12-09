// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"io"
	"strings"
)

// Render one parked-worker lever row, and refuse a lever that names no lever.
// A faithful port of `scripts/parked-lever.py`.
//
// A round that names a lever per parked worker turns "read every pane" into a scan
// only if the lever is a specific act with an owner. "the fleet" and "CI" are the two
// strings a round reaches for when it does not know, and they read exactly like an
// answer — both name something no one in the round can act on, so the operator still
// has to open the pane. The vocabulary is therefore checked here, not described in a
// step file.
//
// ⚠️ A HEADLESS WORKER HAS NO PANE (`--pane -`), while a TAB worker always has one
// (`--pane ?` when its id was not resolved). Collapsing the second into the first
// tells the operator to stop looking for a window that exists.

// parkedLeverFieldSeparator is the row's field separator.
const parkedLeverFieldSeparator = " · "

// parkedLeverOwnerKinds are the two bare owner kinds.
var parkedLeverOwnerKinds = map[string]bool{"manager": true, "operator": true}

// parkedLeverRejected names strings that read as a lever and are not one: a party
// with no act, a system that is not a named watcher, or the wait restated.
var parkedLeverRejected = map[string]bool{
	"the fleet": true, "fleet": true, "the team": true, "team": true,
	"ci": true, "the ci": true, "the pipeline": true, "pipeline": true,
	"someone": true, "somebody": true, "anyone": true, "nobody": true, "them": true,
	"they": true,
	"wait": true, "waiting": true, "time": true, "eventually": true, "later": true,
	"soon": true, "unknown": true, "tbd": true,
}

// ParkedLeverConfig is one row's arguments.
type ParkedLeverConfig struct {
	Pane  string
	Waits string
	Lever string
	Owner string
}

// ParkedLeverJumpLink resolves a pane id to the operator's jump link. An empty
// result means the resolver could not answer, and the caller's fallback is used.
type ParkedLeverJumpLink func(pane string) string

// ParkedLeverRender validates the row and renders it, or returns the refusal reason.
//
// The validation runs BEFORE the jump link is resolved: a refused row must not pay a
// subprocess for a target it is never going to print.
func ParkedLeverRender(config ParkedLeverConfig, jumpLink ParkedLeverJumpLink) (string, error) {
	waits, err := parkedLeverValidateWaits(config.Waits)
	if err != nil {
		return "", err
	}
	lever, err := parkedLeverValidateLever(config.Lever)
	if err != nil {
		return "", err
	}
	owner, err := parkedLeverValidateOwner(config.Owner)
	if err != nil {
		return "", err
	}
	link, err := parkedLeverJumpLinkFor(config.Pane, jumpLink)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		link,
		"waits: " + waits,
		"lever: " + lever,
		"owner: " + owner,
	}, parkedLeverFieldSeparator), nil
}

// RunParkedLever is the CLI: 0 rendered, 2 usage or validation error.
func RunParkedLever(
	config ParkedLeverConfig,
	jumpLink ParkedLeverJumpLink,
	out, errOut io.Writer,
) int {
	line, err := ParkedLeverRender(config, jumpLink)
	if err != nil {
		fmt.Fprintf(errOut, "REFUSED: %s\n", err.Error())
		return 2
	}
	fmt.Fprintln(out, line)
	return 0
}

// parkedLeverValidateWaits returns the wait in the worker's own words.
func parkedLeverValidateWaits(raw string) (string, error) {
	waits := parkedLeverCollapse(raw)
	if waits == "" {
		return "", fmt.Errorf("waits is empty — say what the worker is parked on")
	}
	return waits, nil
}

// parkedLeverValidateLever returns the one act that clears the wait.
func parkedLeverValidateLever(raw string) (string, error) {
	lever := parkedLeverCollapse(raw)
	if lever == "" {
		return "", fmt.Errorf("lever is empty — name the one act that clears the wait")
	}
	if parkedLeverRejected[parkedLeverNorm(lever)] {
		return "", fmt.Errorf("%s names no lever — it is a party or a system, not an act "+
			"with an owner. Name what clears the wait: a manager act, an operator "+
			"decision, or machine: <watcher>.", PyRepr(lever))
	}
	return lever, nil
}

// parkedLeverValidateOwner returns the normalised owner: `manager`, `operator`, or
// `machine: <watcher>`.
func parkedLeverValidateOwner(raw string) (string, error) {
	owner := parkedLeverCollapse(raw)
	if owner == "" {
		return "", fmt.Errorf("owner is empty — one of manager, operator, machine: <watcher>")
	}
	head := parkedLeverNorm(owner)
	if parkedLeverOwnerKinds[head] {
		return head, nil
	}
	if strings.HasPrefix(head, "machine:") {
		watcher := strings.TrimSpace(strings.SplitN(owner, ":", 2)[1])
		if watcher == "" {
			return "", fmt.Errorf("machine: carries no watcher name — say which watcher fires")
		}
		if parkedLeverRejected[parkedLeverNorm(watcher)] {
			return "", fmt.Errorf("%s is not a watcher — name the script or job that fires",
				PyRepr(watcher))
		}
		return "machine: " + watcher, nil
	}
	return "", fmt.Errorf("%s is not an owner — use manager, operator, or machine: <watcher>",
		PyRepr(owner))
}

// parkedLeverJumpLinkFor is the operator's way to reach the pane, degrading to the
// command form when the resolver cannot answer.
func parkedLeverJumpLinkFor(pane string, jumpLink ParkedLeverJumpLink) (string, error) {
	trimmed := strings.TrimSpace(pane)
	switch trimmed {
	case "-":
		return "no pane (headless)", nil
	case "?":
		return "pane unresolved (tab worker — resolve before reporting)", nil
	case "":
		return "", fmt.Errorf("pane is empty — pass a pane id, - for headless, " +
			"or ? for unresolved")
	}
	if jumpLink != nil {
		if line := strings.TrimSpace(jumpLink(trimmed)); line != "" {
			return line, nil
		}
	}
	return "/supervisor:jump " + trimmed, nil
}

// parkedLeverCollapse collapses every whitespace run to one space and trims.
func parkedLeverCollapse(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

// parkedLeverNorm is `parkedLeverCollapse` lowercased.
func parkedLeverNorm(raw string) string {
	return strings.ToLower(parkedLeverCollapse(raw))
}
