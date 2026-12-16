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

	ginkgo.It("fails an inline row that runs the banned command", func() {
		writeFixture(root, "commands/router.md",
			"# R\n\n"+header+"| 1 | Propose | `claude-wrapper propose-managers --post` | *inline* |\n")
		_, stderr, code := runCheck(runManagerProposalRow, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("claude-wrapper propose-managers --post` inline"))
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

var _ = ginkgo.Describe("own-parks-routing", func() {
	// ownParksBody carries every needle the check asserts, one per line, so a spec can
	// drop exactly one and see which assertion fires.
	const (
		routedTok = "routed <routed> (class C → step 7)"
		rowLine   = "| AskUserQuestion | route | class C — ids and questions on this line |"
	)
	files := map[string]string{
		"commands/steps/own-parks.md": strings.Join([]string{
			routedTok,
			rowLine,
			"Read a skip as zero routed",
			"### Is the class-C question the manager's?",
			"it is the operator's",
			"escalated, not routed again",
		}, "\n") + "\n",
		"commands/steps/worker-channels.md": routedTok + "\nper-park routed line\n",
		"agents/goal-wrangler.md":           "carries the question itself\n",
		"commands/goal-drive.md":            "commands/steps/own-parks.md\n",
		"commands/topic-drive.md":           "commands/steps/own-parks.md\n",
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		for rel, body := range files {
			writeFixture(root, rel, body)
		}
	})

	ginkgo.It("passes when every carrier holds its piece", func() {
		stdout, stderr, code := runCheck(runOwnParksRouting, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("5d prints the routed token"))
	})

	ginkgo.It("fails when step 7 stops naming the routed token", func() {
		writeFixture(root, "commands/steps/worker-channels.md", "per-park routed line\n")
		_, stderr, code := runCheck(runOwnParksRouting, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("worker-channels.md: does not carry"))
	})

	ginkgo.It("fails when a manager tier loses its 5d row", func() {
		writeFixture(root, "commands/topic-drive.md", "no row here\n")
		_, stderr, code := runCheck(runOwnParksRouting, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("topic-drive.md: does not carry"))
	})

	ginkgo.It("fails when a carrier is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "agents/goal-wrangler.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runOwnParksRouting, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("goal-wrangler.md: missing"))
	})
})

var _ = ginkgo.Describe("spawn-target", func() {
	const (
		anchor     = "Spawn a worker item 7"
		disqualify = "is not eligible for"
		advisory   = "Advisory, never a refusal"
	)
	home := "# Surface\n\n## Spawn a worker\n\n7. **Decide the TARGET** — per-call only.\n"
	site := func() string { return anchor + "\n" + disqualify + "\n" + advisory + "\n" }

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "docs/fleet-surface.md", home)
		for _, rel := range []string{
			"commands/steps/goal-spawn.md", "commands/open-a2a.md", "agents/goal-spawn-reader.md",
		} {
			writeFixture(root, rel, site())
		}
	})

	ginkgo.It("passes when every registered site carries the binding", func() {
		stdout, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("3 target-reading site(s) cite"))
	})

	ginkgo.It("fails an unregistered file that cites the anchor", func() {
		writeFixture(root, "commands/other.md", site())
		_, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("is not a registered target-reading site"))
	})

	ginkgo.It("fails a site that drops the advisory clause", func() {
		writeFixture(root, "commands/open-a2a.md", anchor+"\n"+disqualify+"\n")
		_, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no advisory clause"))
	})

	ginkgo.It("fails when the home loses its item 7", func() {
		writeFixture(root, "docs/fleet-surface.md", "# Surface\n\n## Spawn a worker\n\nno item\n")
		_, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no item 7"))
	})

	ginkgo.It("fails loudly on an unreadable file, never a silent pass", func() {
		unreadable := filepath.Join(root, "commands", "unreadable.md")
		gomega.Expect(os.WriteFile(unreadable, []byte("x"), 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(unreadable, 0o644) }()
		_, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("spawn-target FAIL"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unreadable.md"))
	})
})

var _ = ginkgo.Describe("batch-4 checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes own-parks-routing", func() {
		stdout, stderr, code := runCheck(runOwnParksRouting, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"own-parks-routing ok: 5d prints the routed token and its per-park lines, step 7 " +
				"parses the same token and takes ids from those lines, the skip case is defined, " +
				"and the wrangler's AskUserQuestion escalation carries the question\n"))
	})

	ginkgo.It("passes spawn-target", func() {
		stdout, stderr, code := runCheck(runSpawnTarget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring(
			"  spawn-target ok: 3 target-reading site(s) cite docs/fleet-surface.md item 7"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("3 citing site(s) accounted for"))
	})
})
