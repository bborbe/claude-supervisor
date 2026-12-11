// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeline_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from scripts/tests/test_worker_drive_state.py.
//
// /supervisor:worker-drive reports its session state as the first header line of
// the §8 report, and the closer's icon must follow it:
//
//	working 🟢 · external 🟡 · decision 🔵 · closed ⚪
//
// A report that fits none of the four prints `unclassified — <reason>` and is
// treated as `decision` (🔵). The rule lives in docs/worker-session-states.md.
//
// A lint over samples the author wrote proves the samples, not the command, so
// the negative control is part of the contract: it feeds the lint a report whose
// `State:` and closer icon disagree and requires it to reject.
const (
	workerStateRepoRoot = "../.."
	workerDriveCommand  = "commands/worker-drive.md"
	workerStateDoc      = "docs/worker-session-states.md"
)

var (
	stateHeaderLine = regexp.MustCompile(`^State:\s+(working|external|decision|closed|unclassified)\b`)
	closerStateLine = regexp.MustCompile(`^(🟢|🟡|🔴|🔵|⚪)\s+(ACTIVE|WAITING|BLOCKED|READY|DONE)\b`)

	expectedStateIcon = map[string]string{
		"working":      "🟢",
		"external":     "🟡",
		"decision":     "🔵",
		"closed":       "⚪",
		"unclassified": "🔵",
	}
	namedStates = []string{"working", "external", "decision", "closed"}

	stateSamples = map[string][]string{
		"working": {
			"State: working 🟢 · a tool call in flight\n" +
				"🟢 ACTIVE · 1 running (make test) · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Next: the test run exits",
			"State: working 🟢 · driving the next open box\n" +
				"🟢 ACTIVE · nothing running · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Next: next tool round",
		},
		"external": {
			"State: external 🟡 · /github-pr-watch armed on bborbe/claude-supervisor#412\n" +
				"🟡 WAITING · 1 running (github-pr-watch) · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Ends: the bot review lands or the watch times out",
			"State: external 🟡 · ScheduleWakeup armed for the deploy check\n" +
				"🟡 WAITING · nothing running (clock-bound) · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Ends: the scheduled wakeup fires (ScheduleWakeup, 15 min)",
		},
		"decision": {
			"State: decision 🔵 · one card minted for the pick\n" +
				"🔵 READY · nothing running · you decide\n" +
				"👤 You: pick — 1. merge on green (recommended) · 2. hold\n" +
				"⏰ Next: your answer on the card",
			"State: decision 🔵 · approve: line on its own card\n" +
				"🔵 READY · nothing running · you decide\n" +
				"👤 You: approve: gh pr merge 412 --merge\n" +
				"⏰ Next: the card is answered",
		},
		"closed": {
			"State: closed ⚪ · task completed, zero open boxes\n" +
				"⚪ DONE · nothing running · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Next: no mechanism is running",
			"State: closed ⚪ · task aborted by the operator\n" +
				"⚪ DONE · nothing running · nothing needed\n" +
				"👤 You: nothing\n" +
				"⏰ Next: no mechanism is running",
		},
	}
)

// lint returns the report's state and closer icon, or an error naming the defect.
func lint(report string) (string, string, error) {
	state := ""
	for _, line := range strings.Split(report, "\n") {
		if match := stateHeaderLine.FindStringSubmatch(line); match != nil {
			state = match[1]
			break
		}
	}
	if state == "" {
		return "", "", fmt.Errorf("report carries no `State:` header line")
	}

	icon := ""
	for _, line := range strings.Split(report, "\n") {
		if match := closerStateLine.FindStringSubmatch(line); match != nil {
			icon = match[1]
			break
		}
	}
	if icon == "" {
		return "", "", fmt.Errorf("report carries no closer state line")
	}

	if want := expectedStateIcon[state]; icon != want {
		return state, icon, fmt.Errorf("State %s expects %s, closer shows %s", state, want, icon)
	}
	return state, icon, nil
}

var _ = ginkgo.Describe("docs: the worker-drive State: header and its closer icon agree", func() {
	ginkgo.It("carries at least two samples per classified state", func() {
		for _, state := range namedStates {
			gomega.Expect(len(stateSamples[state])).To(gomega.BeNumerically(">=", 2),
				"%s has fewer than 2 samples", state)
		}
	})

	ginkgo.It("passes every sample through the lint", func() {
		for state, reports := range stateSamples {
			for index, report := range reports {
				gotState, icon, err := lint(report)
				gomega.Expect(err).NotTo(gomega.HaveOccurred(),
					"sample %d for %s", index+1, state)
				gomega.Expect(gotState).To(gomega.Equal(state))
				gomega.Expect(icon).To(gomega.Equal(expectedStateIcon[state]))
			}
		}
	})

	ginkgo.It("rejects a mismatched icon", func() {
		broken := "State: external 🟡 · a wait\n" +
			"🟢 ACTIVE · nothing running · nothing needed"
		_, _, err := lint(broken)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a report with no State: line", func() {
		_, _, err := lint("🟢 ACTIVE · nothing running · nothing needed")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("treats unclassified as a decision", func() {
		report := "State: unclassified — permission prompt\n" +
			"🔵 READY · nothing running · you decide"
		state, icon, err := lint(report)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(state).To(gomega.Equal("unclassified"))
		gomega.Expect(icon).To(gomega.Equal("🔵"))
	})

	ginkgo.It("keeps the command documenting the header and the rule doc", func() {
		raw, err := os.ReadFile(filepath.Join(workerStateRepoRoot, workerDriveCommand))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		command := string(raw)
		gomega.Expect(command).To(gomega.ContainSubstring("State:"))
		gomega.Expect(command).To(gomega.ContainSubstring(workerStateDoc))
	})

	ginkgo.It("keeps the rule doc naming every state", func() {
		raw, err := os.ReadFile(filepath.Join(workerStateRepoRoot, workerStateDoc))
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "docs/worker-session-states.md is missing")
		document := string(raw)
		for _, state := range namedStates {
			gomega.Expect(document).To(gomega.ContainSubstring("`"+state+"`"),
				"docs/worker-session-states.md does not name the state %q", state)
		}
	})
})
