// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("goal-row-clause", func() {
	const clause = "A declared member goal renders as its own row even with 0 tracked tasks.\n"
	const exemption = "\nThe GOAL branch is exempt by construction.\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, goalRowCarrier, clause+clause+clause+clause+exemption)
		writeFixture(root, "agents/other.md", "clean\n")
		writeFixture(root, "commands/other.md", "clean\n")
		writeFixture(root, "docs/other.md", "clean\n")
	})

	ginkgo.It("passes when the clause is stated four times with the exemption", func() {
		stdout, stderr, code := runCheck(runGoalRowClause, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("stated 4x"))
	})

	ginkgo.It("fails when the clause is stated fewer than four times", func() {
		writeFixture(root, goalRowCarrier, clause+clause+exemption)
		_, stderr, code := runCheck(runGoalRowClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("states the clause 2 time(s)"))
	})

	ginkgo.It("fails when the goal-branch exemption is dropped", func() {
		writeFixture(root, goalRowCarrier, clause+clause+clause+clause)
		_, stderr, code := runCheck(runGoalRowClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("dropped the goal-branch exemption"))
	})

	ginkgo.It("fails when a retracted reading reappears", func() {
		writeFixture(root, "agents/other.md", "the row is derived from its tasks' placement\n")
		_, stderr, code := runCheck(runGoalRowClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries the retracted reading"))
	})
})

var _ = ginkgo.Describe("provenance-sentence", func() {
	const paragraph = "**Both halves come from the store, which is their single producer** " +
		"of recorded_at. (single home: `docs/fleet-surface.md` § Session end).\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/steps/goal-drive.md", "intro\n\n"+paragraph)
		writeFixture(root, "agents/goal-drive.md", "clean\n")
		writeFixture(root, "commands/goal-status.md", "clean\n")
		writeFixture(root, "docs/fleet-surface.md", "clean\n")
	})

	ginkgo.It("passes when the paragraph is stated and no carrier names the snapshot", func() {
		stdout, stderr, code := runCheck(runProvenanceSentence, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("1 verbatim carrier(s)"))
	})

	ginkgo.It("fails when the paragraph's closing is missing", func() {
		writeFixture(root, "commands/steps/goal-drive.md",
			"**Both halves come from the store, which is their single producer** but no closing.\n")
		_, stderr, code := runCheck(runProvenanceSentence, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("not its closing"))
	})

	ginkgo.It("fails when a carrier still names the snapshot", func() {
		writeFixture(root, "agents/goal-drive.md", "the leg reads `recorded_at` from the snapshot\n")
		_, stderr, code := runCheck(runProvenanceSentence, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("still names the snapshot"))
	})
})

var _ = ginkgo.Describe("batch-2 checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes goal-row-clause", func() {
		stdout, stderr, code := runCheck(runGoalRowClause, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^goal-row-clause ok: the clause is stated \d+x in agents/goal-sweep-reader\.md, `))
	})

	ginkgo.It("passes provenance-sentence", func() {
		stdout, stderr, code := runCheck(runProvenanceSentence, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^provenance-sentence ok: 1 verbatim carrier\(s\) of the paragraph; 4 carrier\(s\) `))
	})
})
