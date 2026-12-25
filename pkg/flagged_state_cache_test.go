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
		tick := &FlaggedTick{lastCloser: func(string) (string, bool) {
			reads++
			return "closer-1", true
		}}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(reads).To(gomega.Equal(1))

		// A changed size or mtime re-reads the file.
		gomega.Expect(os.WriteFile(path, []byte("longer\n"), 0o644)).To(gomega.Succeed())
		recent := time.Now().Add(-1 * time.Second)
		gomega.Expect(os.Chtimes(path, recent, recent)).To(gomega.Succeed())
		tick.lastCloser = func(string) (string, bool) {
			reads++
			return "closer-2", true
		}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-2"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("re-reads a closer whose mtime is not strictly older than the read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		// The first read's mtime is in the future, so the cached entry's mtime is
		// never strictly older than its readAt.
		future := time.Now().Add(time.Hour)
		gomega.Expect(os.Chtimes(path, future, future)).To(gomega.Succeed())

		reads := 0
		tick := &FlaggedTick{lastCloser: func(string) (string, bool) {
			reads++
			return "closer-1", true
		}}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(reads).To(gomega.Equal(1))

		// Same size and the SAME mtime: only the readAt guard can force a re-read.
		gomega.Expect(os.WriteFile(path, []byte("two\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, future, future)).To(gomega.Succeed())
		tick.lastCloser = func(string) (string, bool) {
			reads++
			return "closer-2", true
		}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-2"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("does not cache an unreadable session event file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(path, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(path, 0o644) }()

		reads := 0
		tick := &FlaggedTick{lastCloser: func(p string) (string, bool) {
			reads++
			return lastCloserText(p)
		}}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.BeEmpty())
		gomega.Expect(reads).To(gomega.Equal(1))

		// Readable again with the same size and mtime: the failed read must not
		// have been cached.
		gomega.Expect(os.Chmod(path, 0o644)).To(gomega.Succeed())
		tick.lastCloser = func(string) (string, bool) {
			reads++
			return "closer-1", true
		}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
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

	ginkgo.It("re-lists only the project directory whose mtime moved", func() {
		root := ginkgo.GinkgoT().TempDir()
		dirA := filepath.Join(root, "-a")
		dirB := filepath.Join(root, "-b")
		gomega.Expect(os.MkdirAll(dirA, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(dirB, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirA, "s-a.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirB, "s-b.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(dirA, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(dirB, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(root, old, old)).To(gomega.Succeed())

		tick := &FlaggedTick{}
		index := tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index).To(gomega.HaveKey("s-a.jsonl"))
		gomega.Expect(index).To(gomega.HaveKey("s-b.jsonl"))

		// Directory B becomes unreadable; only A's mtime moves. A re-listing of
		// every directory would fail on B and drop its entry; the per-directory
		// refresh must leave B's entry untouched.
		gomega.Expect(os.Chmod(dirB, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(dirB, 0o755) }()
		gomega.Expect(os.WriteFile(filepath.Join(dirA, "s-a2.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(dirA, future, future)).To(gomega.Succeed())

		index = tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index).To(gomega.HaveKey("s-a2.jsonl"))
		gomega.Expect(index).To(gomega.HaveKey("s-a.jsonl"))
		gomega.Expect(index).To(gomega.HaveKey("s-b.jsonl"))
	})

	ginkgo.It("drops a removed transcript from its directory's entries and keeps the other directories'", func() {
		root := ginkgo.GinkgoT().TempDir()
		dirA := filepath.Join(root, "-a")
		dirB := filepath.Join(root, "-b")
		gomega.Expect(os.MkdirAll(dirA, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(dirB, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirA, "s-1.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirA, "s-shared.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirB, "s-shared.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(dirA, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(dirB, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(root, old, old)).To(gomega.Succeed())

		tick := &FlaggedTick{}
		index := tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index["s-shared.jsonl"]).To(gomega.HaveLen(2))

		// Remove A's copies and move A's mtime: A's entries go, B's stay.
		gomega.Expect(os.Remove(filepath.Join(dirA, "s-1.jsonl"))).To(gomega.Succeed())
		gomega.Expect(os.Remove(filepath.Join(dirA, "s-shared.jsonl"))).To(gomega.Succeed())
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(dirA, future, future)).To(gomega.Succeed())

		index = tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index).NotTo(gomega.HaveKey("s-1.jsonl"))
		gomega.Expect(index["s-shared.jsonl"]).To(gomega.Equal([]string{
			filepath.Join(dirB, "s-shared.jsonl"),
		}))
	})

	ginkgo.It("rebuilds the whole listing when the projects root moves", func() {
		root := ginkgo.GinkgoT().TempDir()
		dirA := filepath.Join(root, "-a")
		gomega.Expect(os.MkdirAll(dirA, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirA, "s-1.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(dirA, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(root, old, old)).To(gomega.Succeed())

		tick := &FlaggedTick{}
		gomega.Expect(tick.cachedProjectTranscriptIndex(root)).To(gomega.HaveKey("s-1.jsonl"))

		// A new project directory moves the root's mtime: the rebuild must pick
		// its transcripts up.
		dirC := filepath.Join(root, "-c")
		gomega.Expect(os.MkdirAll(dirC, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dirC, "s-c.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(dirC, old, old)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(root, future, future)).To(gomega.Succeed())

		index := tick.cachedProjectTranscriptIndex(root)
		gomega.Expect(index).To(gomega.HaveKey("s-1.jsonl"))
		gomega.Expect(index).To(gomega.HaveKey("s-c.jsonl"))
	})

	ginkgo.It("does not cache a failed project directory listing", func() {
		root := ginkgo.GinkgoT().TempDir()
		sub := filepath.Join(root, "-proj")
		gomega.Expect(os.MkdirAll(sub, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(sub, "s-1.jsonl"), []byte("{}\n"), 0o644,
		)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(sub, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(sub, 0o755) }()

		tick := &FlaggedTick{}
		gomega.Expect(tick.cachedProjectTranscriptIndex(root)).NotTo(gomega.HaveKey("s-1.jsonl"))

		// Readable again with the same directory mtime: the failed listing must not
		// have been cached.
		gomega.Expect(os.Chmod(sub, 0o755)).To(gomega.Succeed())
		gomega.Expect(tick.cachedProjectTranscriptIndex(root)).To(gomega.HaveKey("s-1.jsonl"))
	})

	ginkgo.It("memoizes a closer read for the duration of one tick", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())

		reads := 0
		tick := &FlaggedTick{lastCloser: func(string) (string, bool) {
			reads++
			return "closer-1", true
		}}
		tick.closerMemo = map[string]string{}
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		// Removed mid-tick: the memo still answers for the tick, so the parked gate
		// and the state pass read the same tail once.
		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.Equal("closer-1"))
		gomega.Expect(reads).To(gomega.Equal(1))

		// Outside a tick (memo nil) the file is stat'ed again and its absence read.
		tick.closerMemo = nil
		gomega.Expect(tick.cachedLastCloser(path)).To(gomega.BeEmpty())
	})
})
