// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

var _ = ginkgo.Describe("Locate and PagePath", func() {
	var vault string

	ginkgo.BeforeEach(func() {
		vault = ginkgo.GinkgoT().TempDir()
	})

	writePage := func(dir string, name string) string {
		full := filepath.Join(vault, dir)
		gomega.Expect(os.MkdirAll(full, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(full, name), []byte("---\n---\n"), 0o644)).
			To(gomega.Succeed())
		return filepath.Join(full, name)
	}

	ginkgo.It("finds a goal page by exact basename", func() {
		want := writePage("24 Goals", "My Goal.md")
		got, reason := ownership.Locate(vault, "My Goal", "goal", "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.Equal(want))
	})

	ginkgo.It("matches the basename case-insensitively", func() {
		want := writePage("24 Goals", "My Goal.md")
		got, reason := ownership.Locate(vault, "my goal", "goal", "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.Equal(want))
	})

	ginkgo.It("reads the older layer name too", func() {
		want := writePage("23 Goals", "Old.md")
		got, reason := ownership.Locate(vault, "Old", "goal", "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.Equal(want))
	})

	ginkgo.It("treats a missing folder as a known absence", func() {
		got, reason := ownership.Locate(vault, "Anything", "goal", "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("never resolves a fleet subject page", func() {
		writePage("24 Goals", "Fleet.md")
		got, reason := ownership.Locate(vault, "Fleet", "fleet", "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("does not fuzzy-match a prefix", func() {
		writePage("24 Goals", "My Goal Extended.md")
		got, _ := ownership.Locate(vault, "My Goal", "goal", "")
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("reports an unreadable folder as a reason, never an absence", func() {
		dir := filepath.Join(vault, "24 Goals")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(dir, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(dir, 0o755) })

		got, reason := ownership.Locate(vault, "Anything", "goal", "")
		if reason == "" {
			ginkgo.Skip("running as a user that can read a 0o000 directory")
		}
		gomega.Expect(got).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.ContainSubstring("unreadable"))
	})

	ginkgo.It("uses an absolute directory override as-is", func() {
		outside := ginkgo.GinkgoT().TempDir()
		want := filepath.Join(outside, "Overridden.md")
		gomega.Expect(os.WriteFile(want, []byte("---\n---\n"), 0o644)).To(gomega.Succeed())

		got, reason := ownership.Locate(vault, "Overridden", "goal", outside)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(got).To(gomega.Equal(want),
			"filepath.Join would nest the absolute override under the vault, unlike os.path.join")
	})

	ginkgo.It("PagePath drops the reason", func() {
		want := writePage("25 Tasks", "A Task.md")
		gomega.Expect(ownership.PagePath(vault, "A Task", "task", "")).To(gomega.Equal(want))
		gomega.Expect(ownership.PagePath(vault, "Nope", "task", "")).To(gomega.BeEmpty())
	})
})
