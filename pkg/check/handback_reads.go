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

// handbackReadsManagerFiles are the manager-facing docs that must state the positive rule:
// in fleet-handback the manager reads only <round>.screen and <round>.digest.
var handbackReadsManagerFiles = []string{
	"commands/fleet-drive.md",
	"commands/steps/round-dispatch.md",
	"commands/steps/fleet-round-tail.md",
	"commands/steps/re-arm.md",
	"commands/steps/drive.md",
	"docs/handback-contract.md",
	"docs/fleet-surface.md",
}

// handbackReadsRule is the positive rule every manager-facing file must carry, so deleting
// the rule cannot satisfy the guard. Compared on whitespace-collapsed text so a line wrap
// does not fail it.
const handbackReadsRule = "reads only `<round>.screen` and `<round>.digest`"

// handbackReadsNoListing is the second half of the rule: the folder is not listed.
const handbackReadsNoListing = "no listing of the folder"

// handbackReadsReceipts are the commands that answer whether a round is finished or still
// in flight — named in the manager-facing docs so the need behind the rule has a legal way.
var handbackReadsReceipts = []string{
	"manager-receipt --start",
	"manager-receipt --finish",
}

// handbackReadsDelegateStep is the drive-leg step, which the manager must never read as its
// own: it runs in the round delegate, and it says so.
const handbackReadsDelegateStep = "commands/steps/drive.md"

// handbackReadsDelegateMarker is the phrase that marks the drive-leg step as the delegate's.
const handbackReadsDelegateMarker = "never in the manager session"

// runHandbackReads guards the manager's read scope in fleet-handback: every manager-facing
// step states positively that the manager reads only <round>.screen and <round>.digest — no
// other file there, no listing of the folder — the receipt commands that answer whether a
// round is finished or in flight are named, and the drive-leg step states it is the
// delegate's, never the manager's.
func runHandbackReads(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	collapsed := map[string]string{}
	for _, rel := range handbackReadsManagerFiles {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			failures = append(failures, fmt.Sprintf(
				"%s: does not exist — the manager-facing steps must stay readable", rel))
			continue
		}
		text := strings.Join(strings.Fields(string(data)), " ")
		collapsed[rel] = text
		if !strings.Contains(text, handbackReadsRule) {
			failures = append(failures, fmt.Sprintf(
				"%s: does not state the rule %q", rel, handbackReadsRule))
		}
		if !strings.Contains(text, handbackReadsNoListing) {
			failures = append(failures, fmt.Sprintf(
				"%s: does not state %q", rel, handbackReadsNoListing))
		}
	}
	all := ""
	for _, text := range collapsed {
		all += " " + text
	}
	for _, receipt := range handbackReadsReceipts {
		if !strings.Contains(all, receipt) {
			failures = append(failures, fmt.Sprintf(
				"no manager-facing doc names %q — the need behind the rule has no legal way", receipt))
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(handbackReadsDelegateStep))); err != nil {
		failures = append(failures, fmt.Sprintf(
			"%s: does not exist — the drive-leg step must stay readable", handbackReadsDelegateStep))
	} else if !strings.Contains(strings.Join(strings.Fields(string(data)), " "), handbackReadsDelegateMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s: does not state it runs in the delegate, %q", handbackReadsDelegateStep, handbackReadsDelegateMarker))
	}
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "handback-reads FAILED: %d problem(s)\n", len(failures))
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"handback-reads ok: %d manager-facing docs state the fleet-handback read rule and the receipt commands\n",
		len(handbackReadsManagerFiles))
	return 0
}
