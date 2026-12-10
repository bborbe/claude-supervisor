// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("topic-sweep-budget", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/topic-drive-act.md",
			"Step 1 reads `scripts/topic-sweep-budget.py` before dispatching.\n\n"+
				"The bound is the `DEFAULT_BUDGET_SECONDS` constant in `topic-sweep-budget.py`.\n\n"+
				"Then dispatch one `supervisor:goal-sweep-reader` per goal.\n\n"+
				"Every branch survives: CONTINUE, TERMINAL: and REFUSED.\n\n"+
				"Pass --dispatch-seconds <n>.\n\n"+
				"Sweep\n  dispatched=3 verdict=CONTINUE\n\n"+
				"Not swept (budget)\n  overshoot=12 last-dispatch=340\n")
		writeFixture(root, "scripts/topic-sweep-budget.py", "DEFAULT_BUDGET_SECONDS = 900\n")
	})

	ginkgo.It("passes when the clause wires the script and restates no value", func() {
		stdout, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"topic-sweep-budget ok: scripts/topic-sweep-budget.py exists, " +
				"agents/topic-drive-act.md names it 2 time(s) before the dispatch, all 3 branch " +
				"tokens survive, it passes --dispatch-seconds, its output carries " +
				"overshoot=/last-dispatch=, and the bound's value is stated nowhere in the prose\n"))
	})

	ginkgo.It("fails when the callee is missing even though the name is mentioned", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "scripts/topic-sweep-budget.py"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist -- the leg would run a command"))
	})

	ginkgo.It("fails when the bound's value is restated in the prose", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"`scripts/topic-sweep-budget.py` bounds the sweep at 900 seconds.\n"+
				"`topic-sweep-budget.py` CONTINUE TERMINAL: REFUSED.\n"+
				"`supervisor:goal-sweep-reader` --dispatch-seconds\n"+
				"Sweep\nNot swept (budget)\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the bound's value `900` appears in agents/topic-drive-act.md"))
	})

	ginkgo.It("fails when the verdict read comes after the dispatch", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"Dispatch one `supervisor:goal-sweep-reader`, then read `scripts/topic-sweep-budget.py`.\n"+
				"`topic-sweep-budget.py` CONTINUE TERMINAL: REFUSED --dispatch-seconds\n"+
				"Sweep\nNot swept (budget)\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("BEFORE it names"))
	})

	ginkgo.It("fails when the output format drops a header", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"`scripts/topic-sweep-budget.py` then `topic-sweep-budget.py` then "+
				"`supervisor:goal-sweep-reader` CONTINUE TERMINAL: REFUSED --dispatch-seconds\n"+
				"Sweep\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Not swept (budget)` header"))
	})

	ginkgo.It("fails closed when the script carries no readable bound", func() {
		writeFixture(root, "scripts/topic-sweep-budget.py", "# the bound moved\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fails closed rather than passing"))
	})
})

var _ = ginkgo.Describe("batch-7a checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes topic-sweep-budget", func() {
		stdout, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring(
			"topic-sweep-budget ok: scripts/topic-sweep-budget.py exists, agents/topic-drive-act.md"))
	})
})
