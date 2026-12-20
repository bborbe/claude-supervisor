// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("py-count", func() {
	var root string

	// baseline writes the ratchet file with the given count and file set.
	baseline := func(count int, files ...string) {
		data, err := json.MarshalIndent(pyCountBaselineDoc{
			Note:  "fixture",
			Count: count,
			Files: files,
		}, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		writeFixture(root, pyCountBaseline, string(data)+"\n")
	}

	// track stages every fixture file under root, so git ls-files sees it as tracked.
	track := func() {
		out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	}

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		out, err := exec.Command("git", "init", "-q", root).CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	})

	ginkgo.It("passes when the count sits at the baseline", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, "scripts/b.py", "# b\n")
		baseline(2, "scripts/a.py", "scripts/b.py")
		track()

		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count ok: 2 production .py file(s) at the baseline\n"))
	})

	ginkgo.It("fails over the baseline and names the new file", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, "scripts/probe-ratchet.py", "# new\n")
		baseline(1, "scripts/a.py")
		track()

		_, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the production .py count is 2, baseline is 1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("  - scripts/probe-ratchet.py: new production .py file"))
		gomega.Expect(stderr).NotTo(gomega.ContainSubstring("scripts/a.py"))
	})

	ginkgo.It("passes under the baseline with a stale-baseline warning", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		baseline(2, "scripts/a.py", "scripts/gone.py")
		track()

		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("1 production .py file(s), below the baseline of 2"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("stale"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("make update-py-baseline"))
	})

	ginkgo.It("ignores a root-level testdata/x.py", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, "testdata/x.py", "# fixture\n")
		baseline(1, "scripts/a.py")
		track()

		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count ok: 1 production .py file(s) at the baseline\n"))
	})

	ginkgo.It("ignores nested testdata segments but not a lookalike directory name", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, "pkg/check/testdata/probe.py", "# fixture\n")
		writeFixture(root, "scripts/tests/testdata/x.py", "# fixture\n")
		writeFixture(root, "mytestdata/y.py", "# production\n")
		baseline(2, "mytestdata/y.py", "scripts/a.py")
		track()

		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count ok: 2 production .py file(s) at the baseline\n"))
	})

	ginkgo.It("ignores untracked and gitignored .py files", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, ".gitignore", "ignored/\n")
		baseline(1, "scripts/a.py")
		track()
		// Written after track() and never staged: a local venv, a dependency tree, and a
		// gitignored directory must not make the ratchet fire.
		writeFixture(root, ".venv/lib/site-packages/vendor.py", "# venv\n")
		writeFixture(root, "node_modules/pkg/tool.py", "# dependency\n")
		writeFixture(root, "ignored/gen.py", "# ignored\n")

		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count ok: 1 production .py file(s) at the baseline\n"))
	})

	ginkgo.It("fails when the baseline file is missing", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		track()

		_, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})

	ginkgo.It("fails when the baseline count and file list disagree", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		baseline(2, "scripts/a.py")
		track()

		_, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("inconsistent"))
	})

	ginkgo.It("rewrites the baseline from the checked-out tree on --update", func() {
		writeFixture(root, "scripts/a.py", "# a\n")
		writeFixture(root, "scripts/b.py", "# b\n")
		writeFixture(root, "testdata/x.py", "# fixture\n")
		track()

		stdout, stderr, code := runCheck6bArgs(runPyCount, root, []string{"--update"})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count baseline updated: 2 production .py file(s)\n"))

		data, err := os.ReadFile(filepath.Join(root, pyCountBaseline))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var doc pyCountBaselineDoc
		gomega.Expect(json.Unmarshal(data, &doc)).To(gomega.Succeed())
		gomega.Expect(doc.Count).To(gomega.Equal(2))
		gomega.Expect(doc.Files).To(gomega.Equal([]string{"scripts/a.py", "scripts/b.py"}))

		stdout, stderr, code = runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"py-count ok: 2 production .py file(s) at the baseline\n"))
	})
})

var _ = ginkgo.Describe("py-count on the shipped tree", func() {
	ginkgo.It("passes against the committed baseline", func() {
		root, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stdout, stderr, code := runCheck(runPyCount, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("py-count ok:"))
	})
})
