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

var _ = ginkgo.Describe("handback-reads", func() {
	// hbrCopyFile copies one file, creating its parent directories.
	hbrCopyFile := func(src, dst string) {
		data, err := os.ReadFile(src)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.MkdirAll(filepath.Dir(dst), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(dst, data, 0o644)).To(gomega.Succeed())
	}

	// hbrSurface copies the real manager-facing docs into a fixture root, so each case
	// starts from the tree as it stands and mutates one thing.
	hbrSurface := func(root string) {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range handbackReadsManagerFiles {
			hbrCopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)),
				filepath.Join(root, filepath.FromSlash(rel)))
		}
		hbrCopyFile(filepath.Join(repoRoot, filepath.FromSlash(handbackReadsDelegateStep)),
			filepath.Join(root, filepath.FromSlash(handbackReadsDelegateStep)))
	}

	// hbrReplace rewrites one fixture file, replacing old with new.
	hbrReplace := func(root, rel, old, new string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(string(data), old, new)), 0o644)).To(gomega.Succeed())
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		hbrSurface(root)
	})

	ginkgo.It("passes on the real manager-facing docs", func() {
		stdout, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("handback-reads ok:"))
	})

	ginkgo.It("fails when a manager-facing doc drops the read rule", func() {
		hbrReplace(root, "commands/steps/round-dispatch.md", "reads only", "may read")
		_, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/round-dispatch.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not state the rule"))
	})

	ginkgo.It("fails when a manager-facing doc drops the no-listing half", func() {
		hbrReplace(root, "commands/steps/drive.md", "no listing of the folder", "the folder")
		_, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/drive.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no listing of the folder"))
	})

	ginkgo.It("fails when the drive-leg step stops saying it is the delegate's", func() {
		hbrReplace(root, "commands/steps/drive.md", "never in the manager session", "every tick")
		_, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/drive.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("never in the manager session"))
	})

	ginkgo.It("fails when no doc names the receipt commands", func() {
		for _, rel := range handbackReadsManagerFiles {
			hbrReplace(root, rel, "manager-receipt", "receipt-x")
		}
		_, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("manager-receipt --start"))
	})

	ginkgo.It("fails when a manager-facing doc is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/steps/re-arm.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runHandbackReads, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/steps/re-arm.md:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})
})
