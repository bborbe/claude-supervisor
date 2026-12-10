// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The fixture tree states the same split in all four places: rows 0, 2–3, 5 go to the delegate
// (with 5d riding 5) and rows 1, 4 stay with the manager. Every mutation below breaks exactly
// one statement.
const (
	roundSplitFixtureRouter = "# Fleet Drive\n\n" +
		"**Split:** rows 0, 2–3, 5 run in `supervisor:fleet-round`; 1, 4 stay: `steps/round-dispatch.md`\n\n" +
		"| # | Step | When | File |\n" +
		"|---|---|---|---|\n" +
		"| 0 | Rules | every tick | `steps/rules.md` |\n" +
		"| 1 | Re-arm | every tick | `steps/re-arm.md` |\n" +
		"| 2 | Sweep | every tick | `steps/sweep.md` |\n" +
		"| 3 | Confirm | when orphan | `steps/confirm.md` |\n" +
		"| 4 | Tail | every tick | `steps/tail.md` |\n" +
		"| 5 | Drive | every tick | `steps/drive.md` |\n"

	roundSplitFixtureDispatch = "# Round Dispatch\n\n" +
		"The delegate reads the step files, runs rows 0, 2–3, 5 — dispatching the legs.\n\n" +
		"You keep rows 1 and 4: the tail and the re-arm.\n"

	roundSplitFixtureAgent = "# Fleet Round\n\n" +
		"## 1. The rows you run\n\n" +
		"| # | Row | Step file |\n" +
		"|---|---|---|\n" +
		"| 0 | Rules | `steps/rules.md` |\n" +
		"| 2 | Sweep | `steps/sweep.md` |\n" +
		"| 3 | Confirm | `steps/confirm.md` |\n" +
		"| 5 | Drive | `steps/drive.md` |\n" +
		"| 5d | Own parks | `steps/own-parks.md` |\n\n" +
		"## 2. The rows you leave alone\n\n" +
		"| # | Row | Why the manager keeps it |\n" +
		"|---|---|---|\n" +
		"| 1 | Re-arm | one-shot per call |\n" +
		"| 4 | Tail | judges the receipt |\n\n" +
		"## 3. Read your own fill level\n"
)

var _ = ginkgo.Describe("round-split", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, roundSplitRouterRel, roundSplitFixtureRouter)
		writeFixture(root, roundSplitDispatchRel, roundSplitFixtureDispatch)
		writeFixture(root, roundSplitAgentRel, roundSplitFixtureAgent)
	})

	ginkgo.It("passes when all four statements agree", func() {
		stdout, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"round-split ok: 4 delegate row(s) and 2 manager row(s) agree across the router, " +
				"the dispatch instruction and both agent tables\n"))
	})

	ginkgo.It("fails a row removed from the agent's run table", func() {
		writeFixture(root, roundSplitAgentRel, strings.Replace(
			roundSplitFixtureAgent,
			"| 3 | Confirm | `steps/confirm.md` |\n", "", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("§ 1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only-router=['3']"))
	})

	ginkgo.It("fails a row added to the agent's leave-alone table", func() {
		writeFixture(root, roundSplitAgentRel, strings.Replace(
			roundSplitFixtureAgent,
			"| 1 | Re-arm | one-shot per call |",
			"| 2 | Sweep | stale |\n| 1 | Re-arm | one-shot per call |", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("agent: assigned to BOTH sessions: ['2']"))
	})

	ginkgo.It("fails a row added to the dispatch manager list", func() {
		// The comparison the second cut forgot: dispatch's manager set was parsed and dropped.
		writeFixture(root, roundSplitDispatchRel, strings.Replace(
			roundSplitFixtureDispatch, "You keep rows 1 and 4:", "You keep rows 1, 3 and 4:", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("manager's rows"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only-dispatch=['3']"))
	})

	ginkgo.It("fails a shrunk router range, naming the row it dropped", func() {
		writeFixture(root, roundSplitRouterRel, strings.Replace(
			roundSplitFixtureRouter, "rows 0, 2–3, 5", "rows 0, 2–3", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only-dispatch=['5']"))
	})

	ginkgo.It("fails a row assigned to neither session", func() {
		// Pairwise agreement is not coverage: drop row 3 from all four statements and every
		// pairwise comparison still holds.
		writeFixture(root, roundSplitRouterRel, strings.Replace(
			roundSplitFixtureRouter, "rows 0, 2–3, 5", "rows 0, 2, 5", 1))
		writeFixture(root, roundSplitDispatchRel, strings.Replace(
			roundSplitFixtureDispatch, "runs rows 0, 2–3, 5", "runs rows 0, 2, 5", 1))
		writeFixture(root, roundSplitAgentRel, strings.Replace(
			roundSplitFixtureAgent, "| 3 | Confirm | `steps/confirm.md` |\n", "", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("NEITHER"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("['3']"))
	})

	ginkgo.It("fails a missing router table", func() {
		writeFixture(root, roundSplitRouterRel, strings.Replace(
			roundSplitFixtureRouter, roundSplitTableHeader, "| row | Step | When | File |", 1))
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no router table"))
	})

	ginkgo.It("fails a missing row-split line", func() {
		writeFixture(root, roundSplitRouterRel, "# Fleet Drive\n\nno split here\n")
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no row-split line"))
	})

	ginkgo.It("fails missing agent headings", func() {
		writeFixture(root, roundSplitAgentRel, "# Fleet Round\n\nno headings\n")
		_, stderr, code := runCheck(runRoundSplit, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("headings not found"))
	})
})

var _ = ginkgo.Describe("round-split row arithmetic", func() {
	ginkgo.It("expands an en-dash range and a comma break", func() {
		want := make(map[string]struct{})
		for _, row := range []string{"0", "2", "3", "4", "5", "6", "7", "8", "9", "10", "12"} {
			want[row] = struct{}{}
		}
		gomega.Expect(roundSplitExpand("0, 2–10, 12")).To(gomega.Equal(want))
	})

	ginkgo.It("rides a sub-row on its parent", func() {
		gomega.Expect(roundSplitBase("5d")).To(gomega.Equal("5"))
		gomega.Expect(roundSplitBase("5b")).To(gomega.Equal("5"))
		gomega.Expect(roundSplitBase("16b")).To(gomega.Equal("16"))
		gomega.Expect(roundSplitExpand("2–10")).To(gomega.HaveKey("5"))
	})

	ginkgo.It("reads a run joined by a word", func() {
		// `18 and 20` is how the dispatch instruction ends its delegate list.
		gomega.Expect(roundSplitExpand("18 and 20")).To(gomega.Equal(
			map[string]struct{}{"18": {}, "20": {}}))
	})
})
