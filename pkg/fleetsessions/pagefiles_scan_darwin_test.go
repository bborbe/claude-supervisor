// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package fleetsessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func mustMkdir(path string) {
	gomega.Expect(os.MkdirAll(path, 0o750)).To(gomega.Succeed())
}

func mustWrite(path, body string) {
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
}

// buildPageDirFixture creates a page directory with a regular page, a non-page,
// a directory named like a page and a symlinked page pointing at a target
// outside the directory.
func buildPageDirFixture() string {
	root := ginkgo.GinkgoT().TempDir()
	pages := filepath.Join(root, "25 Tasks")
	mustMkdir(filepath.Join(pages, "sub.md"))
	mustWrite(filepath.Join(pages, "a.md"), "one")
	mustWrite(filepath.Join(pages, "b.txt"), "two")
	target := filepath.Join(root, "target.md")
	mustWrite(target, "target")
	gomega.Expect(os.Symlink(target, filepath.Join(pages, "link.md"))).To(gomega.Succeed())
	return pages
}

var _ = ginkgo.Describe("bulkListPageDir", func() {
	ginkgo.It("reads names, types and sizes of a page directory", func() {
		pages := buildPageDirFixture()
		entries, err := bulkListPageDir(context.Background(), pages)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(4))
		byName := map[string]dirEntryInfo{}
		for _, entry := range entries {
			byName[entry.name] = entry
		}
		gomega.Expect(byName["a.md"].size).To(gomega.Equal(int64(3)))
		gomega.Expect(byName["a.md"].sizeKnown).To(gomega.BeTrue())
		gomega.Expect(byName["a.md"].objType).To(gomega.Equal(vnodeTypeReg))
		gomega.Expect(byName["sub.md"].objType).To(gomega.Equal(vnodeTypeDir))
	})

	ginkgo.It("follows a symlinked page to its target in listPageDir", func() {
		pages := buildPageDirFixture()
		files := listPageDir(context.Background(), pages)
		gomega.Expect(files).To(gomega.HaveLen(2))
		byFile := map[string]pageFile{}
		for _, file := range files {
			byFile[file.name] = file
		}
		gomega.Expect(byFile["a.md"].size).To(gomega.Equal(int64(3)))
		gomega.Expect(byFile["link.md"].size).To(gomega.Equal(int64(6)))
	})

	ginkgo.It("returns an error for a missing directory", func() {
		_, err := bulkListPageDir(
			context.Background(), filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"),
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("stops with the context error when the context is already cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := bulkListPageDir(ctx, ginkgo.GinkgoT().TempDir())
		gomega.Expect(errors.Is(err, context.Canceled)).To(gomega.BeTrue())
	})
})
