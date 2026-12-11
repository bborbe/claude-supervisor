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

var _ = ginkgo.Describe("drive-audit-budget", func() {
	drive := func(body string) string { return body }

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/goal-drive.md", drive(
			"Clause (1) dispatches `scripts/drive-audit-budget.py` per row.\n\n"+
				"The bound is the `DEFAULT_BUDGET_SECONDS` constant in `drive-audit-budget.py`.\n\n"+
				"Every branch survives: CONTINUE, TERMINAL: and REFUSED.\n\n"+
				"Note that there is no per-tick cap in this clause.\n"))
		writeFixture(root, "scripts/drive-audit-budget.py", "# the bound\n")
	})

	ginkgo.It("passes when the clause names the script, keeps the branches and restates no value", func() {
		stdout, stderr, code := runCheck(runDriveAuditBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-audit-budget ok: scripts/drive-audit-budget.py exists, agents/goal-drive.md " +
				"names it 2 time(s), all 3 branch tokens survive, the bound's value is stated " +
				"nowhere in the prose, and clause (1)'s row-cap prohibition is intact\n"))
	})

	ginkgo.It("fails when the callee is missing even though the name is mentioned", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "scripts/drive-audit-budget.py"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runDriveAuditBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist -- the leg would run a command"))
	})

	ginkgo.It("fails when the bound's value is restated in the prose", func() {
		writeFixture(root, "agents/goal-drive.md", drive(
			"`scripts/drive-audit-budget.py` bounds the audit at 900 seconds.\n"+
				"`drive-audit-budget.py` CONTINUE TERMINAL: REFUSED.\n"+
				"There is no per-tick cap in this clause.\n"))
		_, stderr, code := runCheck(runDriveAuditBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the bound's value `900` appears in agents/goal-drive.md"))
	})

	ginkgo.It("fails when the row-cap prohibition is gone", func() {
		writeFixture(root, "agents/goal-drive.md", drive(
			"`scripts/drive-audit-budget.py` and `drive-audit-budget.py`.\n"+
				"CONTINUE TERMINAL: REFUSED\n"))
		_, stderr, code := runCheck(runDriveAuditBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("row-cap prohibition"))
	})
})

var _ = ginkgo.Describe("drive-ledger-writes", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/fleet-drive.md",
			"Step 7 runs `claude-wrapper drive-ledger merge`, and `claude-wrapper drive-ledger` "+
				"owns the merge.\n"+
				"LEDGER  ~/.claude/state/fleet-drive/ledger.json\n")
		writeFixture(root, "commands/open.md", "no ledger here\n")
		writeFixture(root, "pkg/driveledger/driveledger.go", "package driveledger\n")
	})

	ginkgo.It("passes on a tree whose one writer is the subcommand", func() {
		stdout, stderr, code := runCheck(runDriveLedgerWrites, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-ledger-writes ok: pkg/driveledger/driveledger.go exists, " +
				"agents/fleet-drive.md names `claude-wrapper drive-ledger` 2 time(s), " +
				"`ledger.json` appears once (the report line), and no ledger line " +
				"reaches an inline interpreter across 2 file(s)\n"))
	})

	ginkgo.It("fails when the callee is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "pkg/driveledger/driveledger.go"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runDriveLedgerWrites, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist -- the drive leg would run a command"))
	})

	ginkgo.It("fails when prose names the ledger path a second time", func() {
		writeFixture(root, "commands/open.md", "also write ~/.claude/state/fleet-drive/ledger.json\n")
		_, stderr, code := runCheck(runDriveLedgerWrites, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("not the 1 allowed"))
	})

	ginkgo.It("fails a ledger line that writes through jq", func() {
		writeFixture(root, "agents/fleet-drive.md",
			"Step 7 runs `claude-wrapper drive-ledger merge`, and `claude-wrapper drive-ledger` "+
				"owns the merge.\n"+
				"LEDGER  ~/.claude/state/fleet-drive/ledger.json\n"+
				"jq '.entries' ledger.json > ledger.json\n")
		_, stderr, code := runCheck(runDriveLedgerWrites, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("writes the ledger through an inline interpreter"))
	})
})

var _ = ginkgo.Describe("batch-6a checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes drive-audit-budget", func() {
		stdout, stderr, code := runCheck(runDriveAuditBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-audit-budget ok: scripts/drive-audit-budget.py exists, agents/goal-drive.md " +
				"names it 3 time(s), all 3 branch tokens survive, the bound's value is stated " +
				"nowhere in the prose, and clause (1)'s row-cap prohibition is intact\n"))
	})

	ginkgo.It("passes drive-ledger-writes", func() {
		stdout, stderr, code := runCheck(runDriveLedgerWrites, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring(
			"drive-ledger-writes ok: pkg/driveledger/driveledger.go exists, " +
				"agents/fleet-drive.md names `claude-wrapper drive-ledger` 2 time(s)"))
		gomega.Expect(strings.TrimSpace(stdout)).To(gomega.HaveSuffix("file(s)"))
	})
})
