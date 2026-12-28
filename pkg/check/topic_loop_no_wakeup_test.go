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

var _ = ginkgo.Describe("topic-loop-no-wakeup", func() {
	// tlnwCopyFile copies one file, creating its parent directories.
	tlnwCopyFile := func(src, dst string) {
		data, err := os.ReadFile(src)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.MkdirAll(filepath.Dir(dst), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(dst, data, 0o644)).To(gomega.Succeed())
	}

	// tlnwSurface copies the real topic loop files into a fixture root, so each
	// case starts from the tree as it stands and mutates one thing.
	tlnwSurface := func(root string) {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range topicLoopNoWakeupFiles {
			tlnwCopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)),
				filepath.Join(root, filepath.FromSlash(rel)))
		}
	}

	// tlnwAppend appends text to a fixture file.
	tlnwAppend := func(root, rel, text string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, append(data, []byte(text)...), 0o644)).To(gomega.Succeed())
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		tlnwSurface(root)
	})

	ginkgo.It("passes on the real topic loop files", func() {
		stdout, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("topic-loop-no-wakeup ok:"))
	})

	ginkgo.It("fails when topic-loop.md arms ScheduleWakeup again", func() {
		tlnwAppend(root, "commands/topic-loop.md", "\n`ScheduleWakeup` every `--interval`\n")
		_, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/topic-loop.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("ScheduleWakeup"))
	})

	ginkgo.It("fails when topic-drive.md arms CronCreate again", func() {
		tlnwAppend(root, "commands/topic-drive.md", "\n- CronCreate\n")
		_, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/topic-drive.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("CronCreate"))
	})

	ginkgo.It("fails when round-quiet.md arms a wakeup again", func() {
		tlnwAppend(root, "commands/steps/round-quiet.md", "\n`ScheduleWakeup` with that delay.\n")
		_, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/round-quiet.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("ScheduleWakeup"))
	})

	ginkgo.It("fails when a file drops the sole-wake-source sentence", func() {
		path := filepath.Join(root, "commands/topic-loop.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path,
			[]byte(strings.ReplaceAll(string(data), "sole wake source", "wake source")),
			0o644)).To(gomega.Succeed())
		_, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/topic-loop.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("sole wake source"))
	})

	ginkgo.It("fails when a loop file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/topic-drive.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runTopicLoopNoWakeup, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/topic-drive.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})
})
