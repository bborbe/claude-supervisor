// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs live in package fleetsessions (not fleetsessions_test) because
// listPageDir is unexported; they run under TestFleetSessions.
var _ = ginkgo.Describe("listPageDir", func() {
	ginkgo.It("follows a symlinked page and skips a directory named like a page", func() {
		root := ginkgo.GinkgoT().TempDir()
		pages := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(filepath.Join(pages, "sub.md"), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(pages, "a.md"), []byte("one"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(pages, "b.txt"), []byte("two"), 0o600)).To(gomega.Succeed())
		target := filepath.Join(root, "target.md")
		gomega.Expect(os.WriteFile(target, []byte("target"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(target, filepath.Join(pages, "link.md"))).To(gomega.Succeed())

		files := listPageDir(context.Background(), pages)
		gomega.Expect(files).To(gomega.HaveLen(2))
		byName := map[string]pageFile{}
		for _, file := range files {
			byName[file.name] = file
		}
		gomega.Expect(byName["a.md"].size).To(gomega.Equal(int64(3)))
		gomega.Expect(byName["link.md"].size).To(gomega.Equal(int64(6)))
	})

	ginkgo.It("returns nothing for a missing directory", func() {
		gomega.Expect(listPageDir(
			context.Background(), filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"),
		)).To(gomega.BeEmpty())
	})
})
