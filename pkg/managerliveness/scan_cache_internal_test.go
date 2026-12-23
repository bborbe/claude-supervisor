// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// writeScanFile writes content at path, creating parents, and stamps mtime.
func writeScanFile(path string, content string, modified time.Time) {
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, modified, modified)).To(gomega.Succeed())
}

func newScanRunner(projects, gates string) *Runner {
	return &Runner{Config: Config{ProjectsDir: projects, GateLoopStateDir: gates}}
}

var _ = ginkgo.Describe("the transcript scan", func() {
	var projects string

	ginkgo.BeforeEach(func() {
		projects = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("indexes a transcript by base name and keeps the newest across dirs", func() {
		older := time.Unix(1_760_000_000, 0)
		newer := time.Unix(1_760_000_500, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", older)
		writeScanFile(filepath.Join(projects, "b", "sid1.jsonl"), "{}", newer)
		writeScanFile(filepath.Join(projects, "a", "sid2.jsonl"), "{}", older)

		age, ok := newScanRunner(projects, "").transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(500))
	})

	ginkgo.It("skips a dot-directory, exactly as the glob's `*` did", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, ".hidden", "sid1.jsonl"), "{}", stamp)

		_, ok := newScanRunner(projects, "").transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("stays one level deep: a transcript at the root or under a regular file is not a hit", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "sid1.jsonl"), "{}", stamp)
		// A regular file where a project directory would be: the walk must skip it
		// rather than fail, and nothing under it can exist.
		writeScanFile(filepath.Join(projects, "notadir"), "x", stamp)

		runner := newScanRunner(projects, "")
		_, ok := runner.transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
		_, ok = runner.transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell for a transcript it never saw", func() {
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", time.Unix(1_760_000_000, 0))

		_, ok := newScanRunner(projects, "").transcriptAge("absent", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell when the projects dir cannot be read", func() {
		_, ok := newScanRunner(filepath.Join(projects, "missing"), "").
			transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell when ANY copy of the transcript cannot be stat'ed", func() {
		// A dangling symlink is the one statable-by-name, unreadable-by-stat shape a
		// test can build as a non-root user; a chmod 000 file still stats.
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		gomega.Expect(os.MkdirAll(filepath.Join(projects, "b"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(
			filepath.Join(projects, "gone"),
			filepath.Join(projects, "b", "sid1.jsonl"),
		)).To(gomega.Succeed())

		_, ok := newScanRunner(projects, "").transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("builds the index once per invocation, not once per subject", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		runner := newScanRunner(projects, "")

		first, ok := runner.transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(first).To(gomega.Equal(1000))

		// A transcript added after the first read is invisible to this Runner: the
		// index is the invocation's snapshot, which is what makes the walk O(dirs)
		// instead of O(subjects x dirs).
		writeScanFile(filepath.Join(projects, "a", "sid2.jsonl"), "{}", stamp)
		_, ok = runner.transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())

		// A fresh Runner sees it.
		_, ok = newScanRunner(projects, "").transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the gate scan", func() {
	var gates string

	ginkgo.BeforeEach(func() {
		gates = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("matches a heartbeat by bare filename across every vault", func() {
		writeScanFile(filepath.Join(gates, "vault-a", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))

		age, alive, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(600))
		gomega.Expect(alive).To(gomega.BeTrue())
	})

	ginkgo.It("keeps the newest heartbeat across vaults for the same subject", func() {
		writeScanFile(filepath.Join(gates, "vault-a", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		writeScanFile(filepath.Join(gates, "vault-b", "x.heartbeat"), "", time.Unix(1_760_000_900, 0))

		age, _, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(100))
	})

	ginkgo.It("indexes a dot-named vault directory, unlike the transcript scan", func() {
		// ⚠️ The two scans deliberately disagree here: the transcript side mirrors a
		// glob whose `*` skips dot-entries, while the gate side mirrors a plain
		// ReadDir that does not. Pinned so a "consistency" cleanup cannot flip it.
		writeScanFile(filepath.Join(gates, ".dotvault", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))

		_, _, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("reports loopAlive from the newest heartbeat of ANY subject", func() {
		writeScanFile(filepath.Join(gates, "vault-a", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		writeScanFile(filepath.Join(gates, "vault-a", "y.heartbeat"), "", time.Unix(1_760_001_700, 0))

		_, alive, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_001_800)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(alive).To(gomega.BeTrue())

		// Past GateAlive the loop is down even though the subject still has one.
		_, alive, ok = newScanRunner("", gates).gateWatched("goal--x", 1_760_001_700+GateAlive+1)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(alive).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell for a subject with no heartbeat", func() {
		writeScanFile(filepath.Join(gates, "vault-a", "y.heartbeat"), "", time.Unix(1_760_000_000, 0))

		_, _, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell for every subject when the gate root is unreadable", func() {
		_, _, ok := newScanRunner("", filepath.Join(gates, "missing")).
			gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell when a sibling vault cannot be listed, even if this one can", func() {
		// The scan this replaces aborted on the first unlistable vault directory, so
		// a partial tree answered cannot-tell rather than a verdict drawn from it.
		writeScanFile(filepath.Join(gates, "vault-a", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		unreadable := filepath.Join(gates, "vault-b")
		gomega.Expect(os.MkdirAll(unreadable, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(unreadable, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(unreadable, 0o755) })

		_, _, ok := newScanRunner("", gates).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("builds the index once per invocation", func() {
		writeScanFile(filepath.Join(gates, "vault-a", "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		runner := newScanRunner("", gates)

		_, _, ok := runner.gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())

		writeScanFile(filepath.Join(gates, "vault-a", "z.heartbeat"), "", time.Unix(1_760_000_000, 0))
		_, _, ok = runner.gateWatched("goal--z", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeFalse())

		_, _, ok = newScanRunner("", gates).gateWatched("goal--z", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the shared transcript index", func() {
	var projects string

	ginkgo.BeforeEach(func() {
		projects = ginkgo.GinkgoT().TempDir()
	})

	sharedRunner := func(index *TranscriptIndex) *Runner {
		runner := newScanRunner(projects, "")
		runner.TranscriptIndex = index
		return runner
	}

	ginkgo.It("reuses the listing across invocations while the directories are unchanged", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		index := NewTranscriptIndex()

		age, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))

		// A second invocation over the same unchanged directories sees the same
		// listing: the second runner's transcriptAge answers without a rebuild.
		age, ok = sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))
	})

	ginkgo.It("re-lists when a transcript is added to a project directory", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		index := NewTranscriptIndex()

		_, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())

		writeScanFile(filepath.Join(projects, "a", "sid2.jsonl"), "{}", stamp)
		// Set the directory's mtime explicitly rather than relying on the
		// filesystem to advance it within the test's microsecond window: a
		// coarse-grained filesystem can leave it unchanged.
		gomega.Expect(os.Chtimes(filepath.Join(projects, "a"), stamp, stamp)).To(gomega.Succeed())
		age, ok := sharedRunner(index).transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))
	})

	ginkgo.It("re-lists when a project directory is added", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		index := NewTranscriptIndex()

		_, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())

		writeScanFile(filepath.Join(projects, "b", "sid2.jsonl"), "{}", stamp)
		// The root's mtime moves when a project directory is added; set it
		// explicitly so the spec does not depend on mtime granularity.
		gomega.Expect(os.Chtimes(projects, stamp, stamp)).To(gomega.Succeed())
		age, ok := sharedRunner(index).transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))
	})

	ginkgo.It("re-lists a directory whose recorded mtime is not older than the scan", func() {
		// A change inside the filesystem's timestamp granularity can leave a
		// directory's mtime equal to the recorded value; the scan start time makes
		// that case stale rather than trusted.
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		index := NewTranscriptIndex()
		_, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())

		sub := filepath.Join(projects, "a")
		gomega.Expect(os.Chtimes(sub, index.scannedAt, index.scannedAt)).To(gomega.Succeed())
		index.dirMtimes[sub] = index.scannedAt
		gomega.Expect(index.stale(projects)).To(gomega.BeTrue())
	})

	// The listing is incremental per directory: an unchanged directory keeps its
	// cached files when another directory changes, and a removed directory drops
	// its files.
	ginkgo.It("re-lists only the changed directory and drops a removed one", func() {
		stamp := time.Unix(1_760_000_000, 0)
		writeScanFile(filepath.Join(projects, "a", "sid1.jsonl"), "{}", stamp)
		writeScanFile(filepath.Join(projects, "b", "sid2.jsonl"), "{}", stamp)
		gomega.Expect(os.Chtimes(filepath.Join(projects, "a"), stamp, stamp)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(filepath.Join(projects, "b"), stamp, stamp)).To(gomega.Succeed())
		index := NewTranscriptIndex()

		_, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		_, ok = sharedRunner(index).transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())

		// Directory a changes: a new transcript appears there. Directory b is
		// unchanged and keeps its cached files.
		writeScanFile(filepath.Join(projects, "a", "sid3.jsonl"), "{}", stamp)
		later := stamp.Add(10 * time.Second)
		gomega.Expect(os.Chtimes(filepath.Join(projects, "a"), later, later)).To(gomega.Succeed())

		age, ok := sharedRunner(index).transcriptAge("sid3", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))
		_, ok = sharedRunner(index).transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())

		// Directory b is removed: its transcript is gone from the next scan.
		gomega.Expect(os.RemoveAll(filepath.Join(projects, "b"))).To(gomega.Succeed())
		_, ok = sharedRunner(index).transcriptAge("sid2", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeFalse())
		_, ok = sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("reads an appended transcript's new mtime without re-listing", func() {
		stamp := time.Unix(1_760_000_000, 0)
		path := filepath.Join(projects, "a", "sid1.jsonl")
		writeScanFile(path, "{}", stamp)
		index := NewTranscriptIndex()

		age, ok := sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(1000))

		// An append moves the file's mtime, not the directory's: the listing is
		// reused and the mtime is stat'ed fresh by the next invocation.
		later := stamp.Add(600 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())
		age, ok = sharedRunner(index).transcriptAge("sid1", 1_760_001_000)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(400))
	})
})

var _ = ginkgo.Describe("the shared gate index", func() {
	var gates string

	ginkgo.BeforeEach(func() {
		gates = ginkgo.GinkgoT().TempDir()
	})

	runnerWith := func(index *GateIndex) *Runner {
		runner := newScanRunner("", gates)
		runner.GateIndex = index
		return runner
	}

	ginkgo.It("reuses a directory's heartbeat names while its mtime is unchanged", func() {
		dir := filepath.Join(gates, "vault-a")
		writeScanFile(filepath.Join(dir, "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		old := time.Unix(1_760_000_000, 0)
		gomega.Expect(os.Chtimes(dir, old, old)).To(gomega.Succeed())
		index := NewGateIndex()

		_, _, ok := runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
		_, _, ok = runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("re-lists a directory when its mtime moves", func() {
		dir := filepath.Join(gates, "vault-a")
		writeScanFile(filepath.Join(dir, "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		old := time.Unix(1_760_000_000, 0)
		gomega.Expect(os.Chtimes(dir, old, old)).To(gomega.Succeed())
		index := NewGateIndex()
		_, _, ok := runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())

		// A heartbeat added moves the directory's mtime: the cached names rebuild.
		writeScanFile(filepath.Join(dir, "y.heartbeat"), "", time.Unix(1_760_000_100, 0))
		future := time.Unix(1_760_000_200, 0)
		gomega.Expect(os.Chtimes(dir, future, future)).To(gomega.Succeed())
		_, _, ok = runnerWith(index).gateWatched("goal--y", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())

		// A heartbeat removed moves the directory's mtime again: it is gone.
		gomega.Expect(os.Remove(filepath.Join(dir, "y.heartbeat"))).To(gomega.Succeed())
		later := time.Unix(1_760_000_300, 0)
		gomega.Expect(os.Chtimes(dir, later, later)).To(gomega.Succeed())
		_, _, ok = runnerWith(index).gateWatched("goal--y", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("re-lists a directory whose mtime is not strictly older than the listing", func() {
		dir := filepath.Join(gates, "vault-a")
		writeScanFile(filepath.Join(dir, "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		future := time.Now().Add(time.Hour)
		gomega.Expect(os.Chtimes(dir, future, future)).To(gomega.Succeed())
		index := NewGateIndex()
		_, _, ok := runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())

		// Same future mtime, new file: only the listedAt guard can force a re-list.
		writeScanFile(filepath.Join(dir, "z.heartbeat"), "", time.Unix(1_760_000_000, 0))
		gomega.Expect(os.Chtimes(dir, future, future)).To(gomega.Succeed())
		_, _, ok = runnerWith(index).gateWatched("goal--z", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
	})
	ginkgo.It("serves heartbeat mtimes from the cache within the TTL and re-stats after it", func() {
		dir := filepath.Join(gates, "vault-a")
		writeScanFile(filepath.Join(dir, "x.heartbeat"), "", time.Unix(1_760_000_000, 0))
		old := time.Unix(1_760_000_000, 0)
		gomega.Expect(os.Chtimes(dir, old, old)).To(gomega.Succeed())
		index := NewGateIndex()

		// The first scan stats the heartbeat and caches its mtime.
		age, _, ok := runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(600))

		// Rewriting the heartbeat moves its mtime but not the directory's: within
		// the TTL the cached mtime is served.
		writeScanFile(filepath.Join(dir, "x.heartbeat"), "", time.Unix(1_760_000_500, 0))
		age, _, ok = runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(600))

		// Once the TTL has passed the heartbeat is stat'ed again and the new mtime
		// is seen.
		previous := gateHeartbeatTTL
		gateHeartbeatTTL = time.Nanosecond
		defer func() { gateHeartbeatTTL = previous }()
		time.Sleep(time.Millisecond)
		age, _, ok = runnerWith(index).gateWatched("goal--x", 1_760_000_600)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(100))
	})
})
