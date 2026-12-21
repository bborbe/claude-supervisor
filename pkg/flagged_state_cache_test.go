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

var _ = ginkgo.Describe("the flagged tick's cross-tick caches", func() {
	ginkgo.It("serves an unchanged session event file's closer from the cache", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())

		reads := 0
		tick := &FlaggedTick{lastCloser: func(string) string {
			reads++
			return "closer-1"
		}}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(reads).To(gomega.Equal(1))

		// A changed size or mtime re-reads the file.
		gomega.Expect(os.WriteFile(path, []byte("longer\n"), 0o644)).To(gomega.Succeed())
		recent := time.Now().Add(-1 * time.Second)
		gomega.Expect(os.Chtimes(path, recent, recent)).To(gomega.Succeed())
		tick.lastCloser = func(string) string {
			reads++
			return "closer-2"
		}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-2"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("re-reads a closer whose mtime is not strictly older than the read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())

		reads := 0
		tick := &FlaggedTick{lastCloser: func(string) string {
			reads++
			return "closer-1"
		}}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(reads).To(gomega.Equal(1))

		// Same size, but an mtime not strictly older than the read: a write in the
		// same filesystem timestamp tick as the read cannot be told apart from no
		// change, so the cache must not be trusted.
		gomega.Expect(os.WriteFile(path, []byte("two\n"), 0o644)).To(gomega.Succeed())
		future := time.Now().Add(time.Hour)
		gomega.Expect(os.Chtimes(path, future, future)).To(gomega.Succeed())
		tick.lastCloser = func(string) string {
			reads++
			return "closer-2"
		}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-2"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("answers empty for a missing session event file", func() {
		tick := &FlaggedTick{}
		gomega.Expect(tick.cachedLastCloser(
			filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.jsonl"),
		)).To(gomega.BeEmpty())
	})

	ginkgo.It("caches the project transcript index and rebuilds when a directory mtime moves", func() {
		root := ginkgo.GinkgoT().TempDir()
		sub := filepath.Join(root, "-proj")
		gomega.Expect(os.MkdirAll(sub, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(sub, "s-1.jsonl"), []byte("{}\n"), 0o644,
		)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(sub, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(root, old, old)).To(gomega.Succeed())

		tick := &FlaggedTick{}
		index := tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index).To(gomega.HaveKey("s-1.jsonl"))
		gomega.Expect(index).NotTo(gomega.HaveKey("s-2.jsonl"))

		// Unchanged directory mtimes: the cached index is served.
		gomega.Expect(tick.cachedProjectTranscriptIndex(root)).NotTo(gomega.HaveKey("s-2.jsonl"))

		// A transcript added moves its directory's mtime: the index rebuilds.
		gomega.Expect(os.WriteFile(
			filepath.Join(sub, "s-2.jsonl"), []byte("{}\n"), 0o644,
		)).To(gomega.Succeed())
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(sub, future, future)).To(gomega.Succeed())
		gomega.Expect(tick.cachedProjectTranscriptIndex(root)).To(gomega.HaveKey("s-2.jsonl"))
	})
})
