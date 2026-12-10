// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// routerTable renders a router table with the four-column header the parsers expect.
func routerTable(rows ...string) string {
	lines := []string{"| # | Step | When | File |", "|---|---|---|---|"}
	lines = append(lines, rows...)
	return strings.Join(lines, "\n") + "\n"
}

var _ = ginkgo.Describe("worker-target", func() {
	home := func(soft, hard string) string {
		return "# Surface\n\n## Spawn a worker\n\n" +
			"5. **Respect the fleet-wide worker target** — `maxWorkerSoft`.\n\n" +
			"The default is " + soft + ". The hard default is " + hard + ".\n"
	}
	code := func(soft, hard string) string {
		return "export const DEFAULT_MAX_CONCURRENT = " + soft + "\n" +
			"export const DEFAULT_MAX_CONCURRENT_HARD = " + hard + "\n"
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "docs/fleet-surface.md", home("20", "50"))
		writeFixture(root, "server/spawn-mode.mjs", code("20", "50"))
		writeFixture(root, "commands/steps/tick.md", "read `maxWorkerSoft` at Spawn a worker item 5\n")
	})

	ginkgo.It("passes when prose and code agree", func() {
		stdout, stderr, code := runCheck(runWorkerTarget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("one home (docs/fleet-surface.md Spawn a worker item 5)"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("soft default (20) and the hard default (50)"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("1 referencing file(s)"))
	})

	ginkgo.It("fails when the prose drifts from the code", func() {
		writeFixture(root, "docs/fleet-surface.md", home("25", "50"))
		_, stderr, code := runCheck(runWorkerTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not state `The default is 20`"))
	})

	ginkgo.It("fails when the constant is unreadable", func() {
		writeFixture(root, "server/spawn-mode.mjs", "export const OTHER = 1\n")
		_, stderr, code := runCheck(runWorkerTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("could not read `DEFAULT_MAX_CONCURRENT`"))
	})

	ginkgo.It("fails a referencing file that restates the constant without pointing home", func() {
		writeFixture(root, "commands/steps/tick.md", "read `maxWorkerSoft`\n")
		_, stderr, code := runCheck(runWorkerTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no pointer to the constant's home"))
	})
})
var _ = ginkgo.Describe("round-overlap", func() {
	const marker = "this rule is ABSORBED, never run\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/steps/round-readings.md", "intro\n\n"+marker)
		writeFixture(root, "commands/fleet-tick.md",
			routerTable("| 1 | Read | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-readings.md` |"))
	})

	ginkgo.It("passes when one home is dispatched every tick", func() {
		stdout, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("appears once, in commands/steps/round-readings.md"))
	})

	ginkgo.It("fails when the marker is missing", func() {
		writeFixture(root, "commands/steps/round-readings.md", "no rule\n")
		_, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no file under commands/ carries the rule marker"))
	})

	ginkgo.It("fails a second copy of the marker", func() {
		writeFixture(root, "commands/steps/other.md", marker)
		_, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("appears 2 times"))
	})

	ginkgo.It("fails when the row is not every-tick", func() {
		writeFixture(root, "commands/fleet-tick.md",
			routerTable("| 1 | Read | on a wait | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-readings.md` |"))
		_, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no row's `When` is every-tick"))
	})

	ginkgo.It("fails when only the arm names it", func() {
		writeFixture(root, "commands/fleet-tick.md", "no table\n")
		writeFixture(root, "commands/goal-loop.md",
			routerTable("| 1 | Read | once | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-readings.md` |"))
		_, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only the arm names it"))
	})
})
var _ = ginkgo.Describe("acting-legs", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/fleet-drive.md",
			"# Fleet\n\n## Delegate\n\n"+
				"Row 5d is an acting leg — it needs `write tools`, and a read-only run is not a run of it.\n\n"+
				routerTable("| 5d | Answer | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/own-parks.md` |"))
		writeFixture(root, "commands/steps/own-parks.md",
			"# Own parks\n\nRemember: a read-only execution is not a run of it; see commands/fleet-drive.md.\n")
	})

	ginkgo.It("passes when the carve-out is homed and every leg states it", func() {
		stdout, stderr, code := runCheck(runActingLegs, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("appears once, in commands/fleet-drive.md"))
	})

	ginkgo.It("fails when the carve-out loses its home", func() {
		writeFixture(root, "commands/steps/own-parks.md",
			"# Own parks\n\n5d is an acting leg.\n\nA read-only execution is not a run of it; commands/fleet-drive.md\n")
		_, stderr, code := runCheck(runActingLegs, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("appears 2 times"))
	})

	ginkgo.It("fails when the leg never states its acting status", func() {
		writeFixture(root, "commands/steps/own-parks.md", "see commands/fleet-drive.md\n")
		_, stderr, code := runCheck(runActingLegs, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no acting statement"))
	})

	ginkgo.It("fails when the router no longer dispatches the leg", func() {
		writeFixture(root, "commands/fleet-drive.md",
			"# Fleet\n\nRow 5d is an acting leg — `write tools`, not a `read-only` run.\n\n"+
				routerTable("| 5e | Other | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/other.md` |"))
		_, stderr, code := runCheck(runActingLegs, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("row 5d does not name own-parks.md"))
	})
})

var _ = ginkgo.Describe("batch-5a1 checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes worker-target", func() {
		stdout, stderr, code := runCheck(runWorkerTarget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^  worker-target ok: one home \(docs/fleet-surface\.md Spawn a worker item 5\) states ` +
				`the soft default \(\d+\) and the hard default \(\d+\), agrees with DEFAULT_MAX_CONCURRENT ` +
				`and DEFAULT_MAX_CONCURRENT_HARD, and \d+ referencing file\(s\) point at it rather than ` +
				`restating it\n$`))
	})

	ginkgo.It("passes round-overlap", func() {
		stdout, stderr, code := runCheck(runRoundOverlap, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"round-overlap ok: 'is ABSORBED, never run' appears once, in " +
				"commands/steps/round-readings.md, named by a round-router row that fires every tick\n"))
	})

	ginkgo.It("passes acting-legs", func() {
		stdout, stderr, code := runCheck(runActingLegs, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"acting-legs ok: '5d is an acting leg' appears once, in commands/fleet-drive.md, and " +
				"every acting leg states it at its own home\n"))
	})
})
