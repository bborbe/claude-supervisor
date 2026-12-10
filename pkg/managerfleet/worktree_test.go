// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// gitIn runs one git command in dir and fails the spec on error.
func gitIn(dir string, args ...string) {
	full := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "git %v: %s", args, out)
}

var _ = ginkgo.Describe("the worktree probe", func() {
	var (
		ctx context.Context
		dir string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("reports unknown when there is no cwd", func() {
		verdict, tracked, untracked := managerfleet.WorktreeProbe(ctx, "")
		gomega.Expect(verdict).To(gomega.Equal(managerfleet.WorktreeUnknown))
		gomega.Expect(tracked).To(gomega.BeEmpty())
		gomega.Expect(untracked).To(gomega.Equal(0))
	})

	// Not a repo is its own answer, never `clean`: a session outside a repo has
	// nothing to strand, but that is a different fact from "checked and clean".
	ginkgo.It("reports not-a-repo for a plain directory", func() {
		verdict, _, _ := managerfleet.WorktreeProbe(ctx, dir)
		gomega.Expect(verdict).To(gomega.Equal(managerfleet.WorktreeNotARepo))
	})

	ginkgo.It("reports clean for a committed tree", func() {
		gitIn(dir, "init", "-q")
		gomega.Expect(os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o644)).To(gomega.Succeed())
		gitIn(dir, "add", "f.txt")
		gitIn(dir, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init")

		verdict, tracked, untracked := managerfleet.WorktreeProbe(ctx, dir)
		gomega.Expect(verdict).To(gomega.Equal(managerfleet.WorktreeClean))
		gomega.Expect(tracked).To(gomega.BeEmpty())
		gomega.Expect(untracked).To(gomega.Equal(0))
	})

	ginkgo.It("reports dirty with the tracked line when a tracked file changed", func() {
		gitIn(dir, "init", "-q")
		path := filepath.Join(dir, "f.txt")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		gitIn(dir, "add", "f.txt")
		gitIn(dir, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init")
		gomega.Expect(os.WriteFile(path, []byte("two\n"), 0o644)).To(gomega.Succeed())

		verdict, tracked, _ := managerfleet.WorktreeProbe(ctx, dir)
		gomega.Expect(verdict).To(gomega.Equal(managerfleet.WorktreeDirty))
		gomega.Expect(tracked).To(gomega.HaveLen(1))
		gomega.Expect(tracked[0]).To(gomega.ContainSubstring("f.txt"))
	})

	// An untracked file is not tracked work to strand: it must not flip the
	// verdict, or every session with a scratch file would refuse a close.
	ginkgo.It("stays clean for an untracked file and counts it", func() {
		gitIn(dir, "init", "-q")
		gomega.Expect(os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o644)).To(gomega.Succeed())
		gitIn(dir, "add", "f.txt")
		gitIn(dir, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init")
		gomega.Expect(os.WriteFile(filepath.Join(dir, "scratch.txt"), []byte("x\n"), 0o644)).To(gomega.Succeed())

		verdict, tracked, untracked := managerfleet.WorktreeProbe(ctx, dir)
		gomega.Expect(verdict).To(gomega.Equal(managerfleet.WorktreeClean))
		gomega.Expect(tracked).To(gomega.BeEmpty())
		gomega.Expect(untracked).To(gomega.Equal(1))
	})
})
