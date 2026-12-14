// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// The parity fixture: `testdata/managerquiet/fixtures.json`, captured from
// `scripts/manager-quiet.py` by `testdata/managerquiet/capture.py` before the
// port. Each row carries the argv the capture used and the stdout / stderr /
// exit code it recorded; this test rebuilds the same synthetic vault, replays
// the same warm ticks, and asserts all three byte-identically.
type managerQuietCase struct {
	Name   string   `json:"name"`
	Tasks  []string `json:"tasks"`
	Extra  []string `json:"extra"`
	Warm   int      `json:"warm"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// fixtureGoal and fixtureToday are `capture.py`'s GOAL and TODAY, verbatim.
const (
	fixtureGoal  = "Fixture Goal"
	fixtureToday = "2026-12-15"
)

// fixtureGoalPage is `capture.py`'s GOAL_PAGE, verbatim.
const fixtureGoalPage = `---
page_type: goal
status: in_progress
---
Tags: [[Goal]]

## Tasks
- [ ] [[Fixture Runnable]]
- [ ] [[Fixture Deferred]]
- [ ] [[Fixture Terminal]]
- [ ] [[Fixture Blocked]]
`

// fixtureTasks is `capture.py`'s TASKS map, verbatim. One task per row kind:
// `defer_date` is in the future so the row is quiet; the blocker task is named
// but absent, which is what makes `blocked_by` resolve.
var fixtureTasks = map[string]string{
	"Fixture Runnable": `---
page_type: task
status: in_progress
phase: execution
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A runnable row.
`,
	"Fixture Deferred": `---
page_type: task
status: in_progress
phase: execution
defer_date: "2026-12-20"
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row parked on a future date.
`,
	"Fixture Terminal": `---
page_type: task
status: completed
phase: done
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A closed row.
`,
	"Fixture Blocked": `---
page_type: task
status: in_progress
phase: execution
blocked_by:
    - '[[Fixture Absent Blocker]]'
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row waiting on something that does not exist.
`,
}

func loadManagerQuietCases() []managerQuietCase {
	body, err := os.ReadFile(filepath.Join("testdata", "managerquiet", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []managerQuietCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// buildFixtureVault materialises a vault holding exactly `taskNames`, plus the
// goal page — `capture.py`'s `build()`.
func buildFixtureVault(root string, taskNames []string) string {
	vault := filepath.Join(root, "vault")
	gomega.Expect(os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(
		filepath.Join(vault, "24 Goals", fixtureGoal+".md"),
		[]byte(fixtureGoalPage), 0o600,
	)).To(gomega.Succeed())
	for _, name := range taskNames {
		body, ok := fixtureTasks[name]
		gomega.Expect(ok).To(gomega.BeTrue(), "unknown fixture task %q", name)
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "25 Tasks", name+".md"), []byte(body), 0o600,
		)).To(gomega.Succeed())
	}
	return vault
}

// runFixtureCase replays one captured case and returns its (stdout, stderr, exit).
func runFixtureCase(test managerQuietCase) (string, string, int) {
	root := ginkgo.GinkgoT().TempDir()
	vault := buildFixtureVault(root, test.Tasks)
	state := filepath.Join(root, "state")
	gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())

	base := []string{"--subject", fixtureGoal, "--vault", vault, "--state-dir", state}
	tail := test.Extra
	if len(tail) == 0 {
		tail = []string{"--today", fixtureToday}
	}
	for range test.Warm {
		// Warm ticks RECORD the quiet counter; their output is not captured.
		var sinkOut, sinkErr bytes.Buffer
		runManagerQuiet(append(append(append([]string{}, base...), tail...)),
			&sinkOut, &sinkErr)
	}

	argv := append([]string{}, base...)
	argv = append(argv, "--read-only")
	argv = append(argv, tail...)
	var out, errOut bytes.Buffer
	code := runManagerQuiet(argv, &out, &errOut)
	// The temp path varies per run; normalise it out so the comparison is on the
	// message, not on where the fixture happened to land.
	return out.String(), strings.ReplaceAll(errOut.String(), root, "<tmp>"), code
}

// pinLiveWorkers replaces the live-worker reader with one that reports a
// READABLE, EMPTY ledger — the state the capture recorded for the
// `self-close-terminal` case.
//
// It is a seam rather than a fixture field because the count comes from outside
// the vault and the state dir: the Python capture inherited whatever ledger the
// machine held, and `self-close` is only reachable when that read SUCCEEDS and
// returns zero. An unreadable read is the different verdict `stood-down`.
func pinLiveWorkers() {
	liveWorkerListerFor = func() managerliveness.LiveWorkerLister {
		return pinnedLiveWorkerLister{}
	}
}

type pinnedLiveWorkerLister struct{}

func (pinnedLiveWorkerLister) LiveWorkers(
	context.Context, string,
) ([]string, bool) {
	return []string{}, true
}

var _ = ginkgo.Describe("manager-quiet subcommand", func() {
	ginkgo.BeforeEach(func() {
		pinLiveWorkers()
	})

	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("manager-quiet"))
	})

	ginkgo.It("reproduces every captured case byte for byte", func() {
		for _, test := range loadManagerQuietCases() {
			stdout, stderr, code := runFixtureCase(test)
			gomega.Expect(stdout).To(gomega.Equal(test.Stdout),
				"case %q stdout", test.Name)
			gomega.Expect(stderr).To(gomega.Equal(test.Stderr),
				"case %q stderr", test.Name)
			gomega.Expect(code).To(gomega.Equal(test.Exit),
				"case %q exit", test.Name)
		}
	})

	ginkgo.It("captures verdicts that actually disagree", func() {
		// A fixture where every case returns `armed` is decoration, not evidence.
		// The verdict is state-dependent, so the two warm ticks are what make the
		// disagreement reachable at all.
		verdicts := map[string]bool{}
		for _, test := range loadManagerQuietCases() {
			stdout, _, _ := runFixtureCase(test)
			verdicts[strings.SplitN(stdout, "\t", 2)[0]] = true
		}
		gomega.Expect(verdicts).To(gomega.HaveKey("armed"))
		gomega.Expect(len(verdicts)).To(gomega.BeNumerically(">", 1),
			"every case returned the same verdict: %v", verdicts)
	})

	ginkgo.It("answers stood-down, not self-close, when the live count is unreadable", func() {
		// `self-close` (live count reads zero) and `stood-down` (live count
		// unreadable) are different verdicts, and the unreadable arm must never
		// close a session that still has workers.
		liveWorkerListerFor = func() managerliveness.LiveWorkerLister {
			return unreadableLiveWorkerLister{}
		}
		for _, test := range loadManagerQuietCases() {
			if test.Name != "self-close-terminal" {
				continue
			}
			stdout, _, _ := runFixtureCase(test)
			gomega.Expect(stdout).To(gomega.HavePrefix("stood-down\t"),
				"an unreadable count must not self-close")
		}
	})
})

type unreadableLiveWorkerLister struct{}

func (unreadableLiveWorkerLister) LiveWorkers(context.Context, string) ([]string, bool) {
	return nil, false
}
