// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the dtach transcript index", func() {
	ginkgo.It("finds a transcript across project directories and follows directory changes", func() {
		root := ginkgo.GinkgoT().TempDir()
		dirA := filepath.Join(root, "-proj-a")
		dirB := filepath.Join(root, "-proj-b")
		gomega.Expect(os.MkdirAll(dirA, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(dirB, 0o755)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(dirA, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(dirB, old, old)).To(gomega.Succeed())

		pathB := filepath.Join(dirB, "s-b.jsonl")
		gomega.Expect(os.WriteFile(pathB, []byte("{}\n"), 0o644)).To(gomega.Succeed())

		cache := &dtachTranscriptCache{}
		gomega.Expect(cache.pathIn(root, "s-b")).To(gomega.Equal(pathB))
		gomega.Expect(cache.pathIn(root, "s-missing")).To(gomega.BeEmpty())

		// A transcript added in another project directory is found once that
		// directory's mtime moves.
		pathA := filepath.Join(dirA, "s-a.jsonl")
		gomega.Expect(os.WriteFile(pathA, []byte("{}\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(cache.pathIn(root, "s-a")).To(gomega.Equal(pathA))

		// A removed transcript answers "" once its directory's mtime moves.
		gomega.Expect(os.Remove(pathB)).To(gomega.Succeed())
		gomega.Expect(cache.pathIn(root, "s-b")).To(gomega.BeEmpty())
	})
})
