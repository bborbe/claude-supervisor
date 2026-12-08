// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("manager-proposal-row", func() {
	const header = "| # | Step | When | File |\n|---|---|---|---|\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("passes a clean router", func() {
		writeFixture(root, "commands/router.md",
			"# R\n\n"+header+"| 1 | Do it | Always | `${CLAUDE_PLUGIN_ROOT}/commands/steps/do-it.md` |\n")
		stdout, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("1 router row(s) route no manager proposal"))
	})

	ginkgo.It("fails a row that names the banned step file", func() {
		writeFixture(root, "commands/router.md",
			"# R\n\n"+header+"| 1 | Propose | Always | `${CLAUDE_PLUGIN_ROOT}/commands/steps/propose-manager.md` |\n")
		_, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("routes steps/propose-manager.md"))
	})

	ginkgo.It("fails an inline row that runs the banned script", func() {
		writeFixture(root, "commands/router.md",
			"# R\n\n"+header+"| 1 | Propose | `python3 $P/propose-managers.py --post` | *inline* |\n")
		_, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("propose-managers.py --post` inline"))
	})

	ginkgo.It("fails a vacuous run with no router rows", func() {
		writeFixture(root, "commands/router.md", "# R\n\nno table here\n")
		_, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("vacuous"))
	})
})

var _ = ginkgo.Describe("manager-proposal-row on the shipped tree", func() {
	ginkgo.It("passes", func() {
		root, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stdout, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^manager-proposal-row ok: \d+ router row\(s\) route no manager proposal\n$`))
	})
})
