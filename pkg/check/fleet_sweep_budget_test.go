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

var _ = ginkgo.Describe("fleet-sweep-budget", func() {
	var root string

	const clause = "Step 0 reads `claude-wrapper fleet-sweep-budget` before every pass.\n\n" +
		"The share's value lives in the `fleet-sweep-budget` constant and nowhere else.\n\n" +
		"Then the classification pass: Classify (Step 3).\n\n" +
		"Every branch survives: CONTINUE, TERMINAL: and REFUSED.\n"

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/fleet-sweep-reader.md", clause)
		writeFixture(root, "main_subcmd_fleet_sweep_budget.go",
			"func init() { registerSubcommand(\"fleet-sweep-budget\", runFleetSweepBudget) }\n")
		writeFixture(root, "pkg/fleetsweepbudget/fleetsweepbudget.go",
			"const DefaultSweepSharePercent = 60\n")
	})

	ginkgo.It("passes when the clause wires the helper and restates no value", func() {
		stdout, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("fleet-sweep-budget ok"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("names it 2 time(s) before"))
	})

	ginkgo.It("fails when the callee is missing even though the name is mentioned", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "main_subcmd_fleet_sweep_budget.go"))).
			To(gomega.Succeed())
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not register that subcommand"))
	})

	ginkgo.It("fails when the helper is named only once", func() {
		writeFixture(root, "agents/fleet-sweep-reader.md",
			"Step 0 reads `claude-wrapper fleet-sweep-budget` before every pass.\n"+
				"Classify (Step 3). CONTINUE TERMINAL: REFUSED.\n")
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fewer than the 2"))
	})

	ginkgo.It("fails when the bound's value is restated in the prose", func() {
		writeFixture(root, "agents/fleet-sweep-reader.md",
			"`claude-wrapper fleet-sweep-budget` takes 60 percent of the round.\n"+
				"`fleet-sweep-budget` CONTINUE TERMINAL: REFUSED.\n"+
				"Classify (Step 3).\n")
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"the share's value `60` appears in agents/fleet-sweep-reader.md"))
	})

	ginkgo.It("does not fire on the value inside a larger number", func() {
		// The guard is a standalone number, never a bare substring: a `160` in prose did
		// not restate a `60` bound, and a `strings.Contains` check would call it a red.
		writeFixture(root, "agents/fleet-sweep-reader.md",
			clause+"\nA 160 s sweep is inside the share.\n")
		stdout, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("fleet-sweep-budget ok"))
	})

	ginkgo.It("fails when the verdict read comes after the classification pass", func() {
		writeFixture(root, "agents/fleet-sweep-reader.md",
			"Classify (Step 3) runs first.\n"+
				"Then read `claude-wrapper fleet-sweep-budget`, whose constant lives in "+
				"`fleet-sweep-budget`.\nCONTINUE TERMINAL: REFUSED.\n")
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("BEFORE it names"))
	})

	ginkgo.It("fails when a branch token is dropped", func() {
		writeFixture(root, "agents/fleet-sweep-reader.md",
			"`claude-wrapper fleet-sweep-budget` and `fleet-sweep-budget`.\n"+
				"CONTINUE and TERMINAL: only.\nClassify (Step 3).\n")
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`REFUSED` branch"))
	})

	ginkgo.It("fails closed when the constant cannot be read", func() {
		writeFixture(root, "pkg/fleetsweepbudget/fleetsweepbudget.go", "const Other = 60\n")
		_, stderr, code := runCheck(runFleetSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fails closed"))
	})
})
