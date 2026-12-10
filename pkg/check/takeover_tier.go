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

// The takeover-tier guard pins both halves of one hand-down. `agents/topic-drive-act.md`
// resolves the keeper at `--tier topic`, then dispatches `agents/goal-drive.md` for a goal this
// tier keeps; goal-drive runs the same takeover gate and its tier is an INPUT — unnamed, it asks
// one rung below the keeper the topic tier just proved, answers `report topic`, and holds every
// row (the measured zero-act round of 2026-12-01).
//
// A prose input is exactly what a later edit drops silently: the dispatch reads fine, the gate
// reads fine, and the round acts on nothing. So the guard proves the text is present and the old
// constant is gone. It does not prove a round acted; the round's own drive artifact is that
// evidence.
const (
	takeoverTierTopicRel = "agents/topic-drive-act.md"
	takeoverTierGoalRel  = "agents/goal-drive.md"

	// takeoverTierTopicMarker is the hand-down the topic act leg must state on its dispatch.
	takeoverTierTopicMarker = "tier: topic"
	// takeoverTierGoalMarker is the input goal-drive's gate line must read.
	takeoverTierGoalMarker = "the tier your dispatch named"
	// takeoverTierOldConstant is the constant this change replaces — asking as `goal` for a
	// topic-kept goal holds every row.
	takeoverTierOldConstant = "--tier <this leg's tier>"
)

// runTakeoverTier ports check-takeover-tier.py: the topic act leg names `tier: topic` on its
// goal-drive dispatch, and goal-drive's gate line reads the named tier with its `goal` default
// instead of the constant.
func runTakeoverTier(root string, _ []string, stdout, stderr io.Writer) int {
	failures := takeoverTierTopicFailures(root)
	failures = append(failures, takeoverTierGoalFailures(root)...)

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "takeover-tier FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintln(stdout,
		"takeover-tier ok: the topic act leg names tier: topic and goal-drive reads the named tier")
	return 0
}

// takeoverTierTopicFailures checks the dispatch half: the topic act leg names the tier.
func takeoverTierTopicFailures(root string) []string {
	text, err := os.ReadFile(filepath.Join(root, takeoverTierTopicRel))
	if err != nil {
		return []string{fmt.Sprintf("%s: cannot be read: %v", takeoverTierTopicRel, err)}
	}
	if strings.Contains(string(text), takeoverTierTopicMarker) {
		return nil
	}
	return []string{fmt.Sprintf(
		"%s: the goal-drive dispatch does not name %s.\n"+
			"      Unnamed, goal-drive asks as `goal` and holds every row this tier keeps.",
		takeoverTierTopicRel, pyRepr(takeoverTierTopicMarker))}
}

// takeoverTierGoalFailures checks the gate half: goal-drive reads the named tier, and the
// constant it replaces is gone.
func takeoverTierGoalFailures(root string) []string {
	text, err := os.ReadFile(filepath.Join(root, takeoverTierGoalRel))
	if err != nil {
		return []string{fmt.Sprintf("%s: cannot be read: %v", takeoverTierGoalRel, err)}
	}
	body := string(text)
	var failures []string
	if !strings.Contains(body, takeoverTierGoalMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s: the gate line does not read %s.\n"+
				"      The tier is an input; a constant re-holds the topic tier's rows.",
			takeoverTierGoalRel, pyRepr(takeoverTierGoalMarker)))
	}
	if strings.Contains(body, takeoverTierOldConstant) {
		failures = append(failures, fmt.Sprintf(
			"%s: still carries %s.\n"+
				"      That constant is the defect: it asks as `goal` for a topic-kept goal.",
			takeoverTierGoalRel, pyRepr(takeoverTierOldConstant)))
	}
	return failures
}
