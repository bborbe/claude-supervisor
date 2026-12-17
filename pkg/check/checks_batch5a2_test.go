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
		writeFixture(root, "cmd/close-worker/main.go", "// close\n")
		writeFixture(root, "commands/steps/drive.md", "run close-worker then close-worker; sdk-cli\n")
		writeFixture(root, "agents/fleet-drive.md",
			"close-worker, commands/steps/drive.md, sdk-cli\n")
		writeFixture(root, "agents/goal-drive.md", "close-worker and close-worker; sdk-cli\n")
		writeFixture(root, "commands/fleet-drive.md", "close-worker\n")
		writeFixture(root, "commands/steps/reap.md", "close-worker\n")
	})

	ginkgo.It("passes when every leg names the close", func() {
		stdout, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("headless-reap-close ok: cmd/close-worker/main.go exists"))
	})

	ginkgo.It("fails when the close command is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "cmd/close-worker/main.go"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("cmd/close-worker/main.go does not exist"))
	})

	ginkgo.It("fails when the caller mentions the close only once", func() {
		writeFixture(root, "commands/steps/drive.md", "close-worker; sdk-cli\n")
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fewer than the 2"))
	})

	ginkgo.It("does not count the stale close-worker.py form as a mention", func() {
		writeFixture(root, "commands/steps/drive.md", "run close-worker.py then close-worker.py; sdk-cli\n")
		_, stderr, code := runCheck(runHeadlessReapClose, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fewer than the 2"))
	})

	ginkgo.It("fails when the retired rule reappears", func() {
		writeFixture(root, "commands/fleet-drive.md",
			"close-worker\n\nClose via `/supervisor:close` only.\n")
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

var _ = ginkgo.Describe("batch-5a2 checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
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
			`^headless-reap-close ok: cmd/close-worker/main\.go exists, commands/steps/drive\.md names ` +
				"`close-worker`" + ` \d+ time\(s\) and ` + "`sdk-cli`" + `, agents/fleet-drive\.md points at the caller, ` +
				`agents/goal-drive\.md names ` + "`close-worker`" + ` \d+ time\(s\) and ` + "`sdk-cli`" + `, ` +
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
