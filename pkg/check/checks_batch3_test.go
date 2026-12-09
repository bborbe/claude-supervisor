// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("necessity-templates", func() {
	// readerBody is a minimal carrier that satisfies every pinned site: three
	// two-source `needed:` rows, one foundation row, one plain and one unproven
	// `not needed` row, the product row and three summary lines.
	serves := "needed: <task> — serves <SC<n>|DoD<n>>: \"<served line>\" ← \"<task line>\""
	readerBody := func() string {
		lines := []string{
			"# head",
			"",
			"```text",
			serves,
			serves,
			serves,
			"needed: <task> — foundation for <SC<n>|DoD<n>>: \"<the foundation line>\" ← \"<task line>\"",
			"not needed: <task> — serves none of {Success Criteria, Definition of Done}, checked against those two",
			"not needed: <task> — unproven: <which of the two>, checked against {Success Criteria, Definition of Done}",
			necessityProductRow,
			"```",
			"",
			necessitySummaryLine,
			"",
			necessitySummaryLine,
			"",
			necessitySummaryLine,
		}
		return strings.Join(lines, "\n") + "\n"
	}
	verifyBody := func() string {
		return "# head\n\n" +
			"- It must carry " + necessityVerifyRule + ".\n" +
			"- " + necessityVerifyRule + ".\n"
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, necessityReader, readerBody())
		writeFixture(root, necessityVerify, verifyBody())
	})

	ginkgo.It("passes when every site is pinned", func() {
		stdout, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("4 row shape(s) pinned at their exact sites"))
	})

	ginkgo.It("fails when a row shape loses a site", func() {
		writeFixture(root, necessityReader, strings.Replace(readerBody(),
			serves+"\n", "", 1))
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("want exactly 3"))
	})

	ginkgo.It("fails when the sites of one shape read differently", func() {
		writeFixture(root, necessityReader, strings.Replace(readerBody(),
			serves, "needed: <task> — serves <other>", 1))
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("more than one shape"))
	})

	ginkgo.It("fails when the retired goal-sentence source reappears", func() {
		writeFixture(root, necessityReader, readerBody()+
			"The retired source "+necessityRetired+" is gone.\n")
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("retired goal-sentence source"))
	})

	ginkgo.It("fails when the product row drifts", func() {
		writeFixture(root, necessityReader, strings.Replace(readerBody(),
			necessityProductRow, "product: <task> — output of <goal>", 1))
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`product:` row"))
	})

	ginkgo.It("fails when the consumer loses the serving-row rule", func() {
		writeFixture(root, necessityVerify, "# head\n\n- no rule here.\n")
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("serving-row rule on 0 line(s)"))
	})

	ginkgo.It("fails when an agent file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, necessityVerify))).To(gomega.Succeed())
		_, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})
})

var _ = ginkgo.Describe("batch-3 checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes necessity-templates", func() {
		stdout, stderr, code := runCheck(runNecessityTemplates, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"necessity-templates ok: 4 row shape(s) pinned at their exact sites; `product:` row " +
				"and summary line unchanged; manager-verify requires a serving row\n"))
	})
})
