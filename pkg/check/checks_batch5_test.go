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

var _ = ginkgo.Describe("wrote-nothing", func() {
	// The fixture is assembled from the marker list so a marker added later cannot make the
	// pass case silently vacuous; the count spec below pins the list's size.
	driveBody := func() string {
		lines := []string{"# Fleet drive"}
		for _, m := range wroteNothingRequired {
			lines = append(lines, m.marker)
		}
		return strings.Join(lines, "\n") + "\n"
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/fleet-drive.md", driveBody())
	})

	ginkgo.It("pins the marker set at sixteen properties", func() {
		gomega.Expect(wroteNothingRequired).To(gomega.HaveLen(16))
	})

	ginkgo.It("requires the Go spawn-ledger invocation, not the retired script", func() {
		var markers []string
		for _, m := range wroteNothingRequired {
			markers = append(markers, m.marker)
		}
		gomega.Expect(markers).To(gomega.ContainElement("claude-wrapper spawn-ledger --json"))
		gomega.Expect(strings.Join(markers, "\n")).NotTo(gomega.ContainSubstring("spawn-ledger.py"))
	})

	ginkgo.It("passes when every property is stated", func() {
		stdout, stderr, code := runCheck(runWroteNothing, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("the drive leg names the class"))
	})

	ginkgo.It("matches case-folded, so a reworded capital does not fail", func() {
		writeFixture(root, "agents/fleet-drive.md", strings.ToUpper(driveBody()))
		_, stderr, code := runCheck(runWroteNothing, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})

	ginkgo.It("fails when a property is dropped", func() {
		writeFixture(root, "agents/fleet-drive.md",
			strings.Replace(driveBody(), "the worker wrote\n", "", 1))
		_, stderr, code := runCheck(runWroteNothing, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("1 problem(s)"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the worker wrote"))
	})

	ginkgo.It("fails when the drive leg is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "agents/fleet-drive.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runWroteNothing, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("is missing"))
	})
})

var _ = ginkgo.Describe("headless-reap-close", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "scripts/close-worker.py", "# close\n")
		writeFixture(root, "commands/steps/drive.md", "run close-worker.py then close-worker.py; sdk-cli\n")
		writeFixture(root, "agents/fleet-drive.md",
			"close-worker.py, commands/steps/drive.md, sdk-cli\n")
		writeFixture(root, "agents/goal-drive.md", "close-worker.py and close-worker.py; sdk-cli\n")
		writeFixture(root, "commands/fleet-drive.md", "close-worker.py\n")
		writeFixture(root, "commands/steps/reap.md", "close-worker.py\n")
	})

	ginkgo.It("passes when every leg names the close", func() {
		stdout, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("headless-reap-close ok: scripts/close-worker.py exists"))
	})

	ginkgo.It("fails when the script is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "scripts/close-worker.py"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("scripts/close-worker.py does not exist"))
	})

	ginkgo.It("fails when the caller mentions the close only once", func() {
		writeFixture(root, "commands/steps/drive.md", "close-worker.py; sdk-cli\n")
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fewer than the 2"))
	})

	ginkgo.It("fails when the retired rule reappears", func() {
		writeFixture(root, "commands/fleet-drive.md",
			"close-worker.py\n\nClose via `/supervisor:close` only.\n")
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("still carries the retired rule"))
	})
})

var _ = ginkgo.Describe("open-hand-run", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/open.md", "POST to api/1.0/open and print the rows\n")
	})

	ginkgo.It("passes a thin caller", func() {
		stdout, stderr, code := runCheck(runOpenHandRun, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"open-hand-run OK: commands/open.md is a thin caller of the open endpoint\n"))
	})

	ginkgo.It("fails a hand-run spawn", func() {
		writeFixture(root, "commands/open.md", "api/1.0/open\nwezterm cli spawn --cwd x\n")
		stdout, _, code := runCheck(runOpenHandRun, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("carries `wezterm cli spawn`"))
	})

	ginkgo.It("fails when no endpoint is named", func() {
		writeFixture(root, "commands/open.md", "do something\n")
		stdout, _, code := runCheck(runOpenHandRun, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("names neither `api/1.0/open` nor `open_rows`"))
	})

	ginkgo.It("fails when the command file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/open.md"))).To(gomega.Succeed())
		stdout, _, code := runCheck(runOpenHandRun, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("is missing"))
	})
})

var _ = ginkgo.Describe("gate-class-order", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/steps/goal-gates.md",
			"# Gates\n\nFirst, classify the gate before you act on it.\n\nThen attention-ask.py post.\n")
	})

	ginkgo.It("passes when the class test comes first", func() {
		stdout, stderr, code := runCheck(runGateClassOrder, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("precedes the post call at char"))
	})

	ginkgo.It("fails when the post comes first", func() {
		writeFixture(root, "commands/steps/goal-gates.md",
			"# Gates\n\nattention-ask.py post first.\n\nclassify the gate before you act on it.\n")
		_, stderr, code := runCheck(runGateClassOrder, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the class test must come FIRST"))
	})

	ginkgo.It("fails when the class test is absent", func() {
		writeFixture(root, "commands/steps/goal-gates.md", "# Gates\n\nattention-ask.py post\n")
		_, stderr, code := runCheck(runGateClassOrder, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not carry the class test"))
	})

	ginkgo.It("passes with no post call to order against", func() {
		writeFixture(root, "commands/steps/goal-gates.md", "# Gates\n\nclassify the gate before you act on it.\n")
		stdout, stderr, code := runCheck(runGateClassOrder, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("no post call"))
	})
})

var _ = ginkgo.Describe("batch-5 checks on the shipped tree", func() {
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

	ginkgo.It("passes wrote-nothing", func() {
		stdout, stderr, code := runCheck(runWroteNothing, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"wrote-nothing ok: the drive leg names the class, takes the spawn time from the spawn " +
				"ledger's `spawned_at`, refuses claude_session_started, admits the headless population, " +
				"reads mtime and the ledger with executable commands, names the join key, honours a " +
				"grace window, wires the verdict into the round's counts, and states both its positive " +
				"control and its evidential limit\n"))
	})

	ginkgo.It("passes headless-reap-close", func() {
		stdout, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^headless-reap-close ok: scripts/close-worker\.py exists, commands/steps/drive\.md names ` +
				`it \d+ time\(s\) and ` + "`sdk-cli`" + `, agents/fleet-drive\.md points at the caller, ` +
				`agents/goal-drive\.md names it \d+ time\(s\) and ` + "`sdk-cli`" + `, ` +
				`commands/fleet-drive\.md carries the rule without the retired literal, and ` +
				`commands/steps/reap\.md carries the carve-out\n$`))
	})

	ginkgo.It("passes open-hand-run", func() {
		stdout, stderr, code := runCheck(runOpenHandRun, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"open-hand-run OK: commands/open.md is a thin caller of the open endpoint\n"))
	})

	ginkgo.It("passes gate-class-order", func() {
		stdout, stderr, code := runCheck(runGateClassOrder, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^gate-class-order ok: class test at char \d+ precedes the post call at char \d+\n$`))
	})
})
