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

var _ = ginkgo.Describe("goal-closure-no-abort", func() {
	// gcnCopyFile copies one file, creating its parent directories.
	gcnCopyFile := func(src, dst string) {
		data, err := os.ReadFile(src)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.MkdirAll(filepath.Dir(dst), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(dst, data, 0o644)).To(gomega.Succeed())
	}

	// gcnSurface copies the real closure surface, docs/ and a probe script into a fixture
	// root, so each case starts from the tree as it stands and mutates one thing.
	gcnSurface := func(root string) {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range goalClosureNoAbortFiles {
			gcnCopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)),
				filepath.Join(root, filepath.FromSlash(rel)))
		}
		docs, err := filepath.Glob(filepath.Join(repoRoot, "docs", "*.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, src := range docs {
			gcnCopyFile(src, filepath.Join(root, "docs", filepath.Base(src)))
		}
		// A script that legitimately uses os.unlink and writes `status aborted` — the
		// scripts/ walk forbids only the three old-rule tokens.
		writeFixture(root, "scripts/probe.py",
			"import os\nos.unlink('/tmp/x')\nmsg = 'status aborted'\n")
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		gcnSurface(root)
	})

	ginkgo.It("passes on the real closure surface", func() {
		stdout, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("goal-closure-no-abort ok:"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("states the new rule"))
	})

	ginkgo.It("fails when goal-closure.md names status aborted again", func() {
		path := filepath.Join(root, "commands/steps/goal-closure.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, append(data,
			[]byte("\nvault-cli task set \"<task>\" status aborted --vault \"<vault>\"\n")...), 0o644)).
			To(gomega.Succeed())

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/goal-closure.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("status aborted"))
	})

	ginkgo.It("fails when goal-closure.md names task remove again", func() {
		path := filepath.Join(root, "commands/steps/goal-closure.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, append(data,
			[]byte("\nvault-cli task remove \"<task>\" goals \"[[<goal>]]\"\n")...), 0o644)).
			To(gomega.Succeed())

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("task remove"))
	})

	ginkgo.It("fails when Step 0b reappears in the closure step", func() {
		path := filepath.Join(root, "commands/steps/goal-closure.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, append(data,
			[]byte("\n## Step 0b — move open linked tasks out\n")...), 0o644)).To(gomega.Succeed())

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Step 0b"))
	})

	ginkgo.It("fails when a docs page restates the abort-at-close rule", func() {
		writeFixture(root, "docs/session-progress.md",
			"leftover tasks are aborted at close (Step 0b)\n")

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("docs/session-progress.md:1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("aborted at close"))
	})

	ginkgo.It("allows unlink in scripts but fails on Step 0b there", func() {
		writeFixture(root, "scripts/probe2.py", "x = 'Step 0b'\n")

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("scripts/probe2.py:1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Step 0b"))
		gomega.Expect(stderr).NotTo(gomega.ContainSubstring("scripts/probe.py"))
	})

	ginkgo.It("fails when the closure step states none of the new rule", func() {
		path := filepath.Join(root, "commands/steps/goal-closure.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		text := strings.ReplaceAll(string(data), "children keep running", "tasks continue")
		text = strings.ReplaceAll(text, "leaves linked tasks untouched", "touches no task")
		gomega.Expect(os.WriteFile(path, []byte(text), 0o644)).To(gomega.Succeed())

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("states none of"))
	})

	ginkgo.It("fails when a closure-surface file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/goal-drive.md"))).To(gomega.Succeed())

		_, stderr, code := runCheck(runGoalClosureNoAbort, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/goal-drive.md: does not exist"))
	})
})
