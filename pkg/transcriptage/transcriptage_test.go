// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transcriptage_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
)

func TestTranscriptAge(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Transcript Age Suite")
}

// writeTranscript writes a transcript aged by age and returns its path.
func writeTranscript(projectsDir, project, sid string, age time.Duration, now time.Time) string {
	dir := filepath.Join(projectsDir, project)
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, sid+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
	when := now.Add(-age)
	gomega.Expect(os.Chtimes(path, when, when)).To(gomega.Succeed())
	return path
}

var _ = ginkgo.Describe("FreshIDs", func() {
	var (
		projectsDir string
		now         time.Time
	)

	ginkgo.BeforeEach(func() {
		projectsDir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
	})

	ginkgo.It("returns only the ids written inside the window", func() {
		writeTranscript(projectsDir, "-Users-b-me", "fresh", 30*time.Second, now)
		writeTranscript(projectsDir, "-Users-b-me", "stale", 10*time.Minute, now)

		reader := transcriptage.New(transcriptage.Config{
			ProjectsDir: projectsDir,
			Now:         func() time.Time { return now },
		})

		got := reader.FreshIDs(5 * time.Minute)

		gomega.Expect(got).To(gomega.HaveKey("fresh"))
		gomega.Expect(got).NotTo(gomega.HaveKey("stale"))
	})

	ginkgo.It("returns an empty set when the root cannot be read", func() {
		reader := transcriptage.New(transcriptage.Config{
			ProjectsDir: filepath.Join(projectsDir, "no-such-dir"),
			Now:         func() time.Time { return now },
		})

		gomega.Expect(reader.FreshIDs(5 * time.Minute)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("Age", func() {
	var (
		projectsDir string
		now         time.Time
	)

	ginkgo.BeforeEach(func() {
		projectsDir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
	})

	reader := func() *transcriptage.Reader {
		return transcriptage.New(transcriptage.Config{
			ProjectsDir: projectsDir,
			Now:         func() time.Time { return now },
		})
	}

	ginkgo.It("reads the transcript's own mtime", func() {
		writeTranscript(projectsDir, "-Users-x-proj", "aaaa1111", 90*time.Second, now)
		age, failed := reader().Age("aaaa1111")
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(age).To(gomega.Equal(90.0))
	})

	ginkgo.It("uses the newest of several transcripts for one id", func() {
		writeTranscript(projectsDir, "-Users-x-one", "aaaa1111", 10*time.Minute, now)
		writeTranscript(projectsDir, "-Users-x-two", "aaaa1111", 2*time.Minute, now)
		age, failed := reader().Age("aaaa1111")
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(age).To(gomega.Equal(120.0))
	})

	ginkgo.It("reports an absent transcript as infinite age, not a failure", func() {
		age, failed := reader().Age("absent")
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(age).To(gomega.BeNumerically(">", 1e300))
	})

	ginkgo.It("keeps the failed flag on the memoised second read", func() {
		// A dangling symlink named like a transcript makes os.Stat fail, which is the one
		// way to reach the failed branch without a permissions trick.
		dir := filepath.Join(projectsDir, "p")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "dddd4444.jsonl"))).To(gomega.Succeed())

		reader := reader()
		firstAge, firstFailed := reader.Age("dddd4444")
		gomega.Expect(firstFailed).To(gomega.BeTrue())
		gomega.Expect(firstAge).To(gomega.BeNumerically(">", 1e300))

		// The second call must not report the same id as a clean absent reading.
		secondAge, secondFailed := reader.Age("dddd4444")
		gomega.Expect(secondFailed).To(gomega.BeTrue())
		gomega.Expect(secondAge).To(gomega.BeNumerically(">", 1e300))
	})

	ginkgo.It("skips a dot-named project directory, matching glob", func() {
		writeTranscript(projectsDir, ".hidden", "aaaa1111", time.Minute, now)
		age, failed := reader().Age("aaaa1111")
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(age).To(gomega.BeNumerically(">", 1e300))
	})
})

var _ = ginkgo.Describe("ResolveSessionID", func() {
	ginkgo.It("resolves a unique prefix to the full id", func() {
		projectsDir := ginkgo.GinkgoT().TempDir()
		writeTranscript(projectsDir, "p", "589ae29d-8ae3-4007-9c0b-65f11ff3355d", time.Minute, time.Now())
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: projectsDir})
		full, ambiguous := reader.ResolveSessionID("589ae29d")
		gomega.Expect(ambiguous).To(gomega.BeFalse())
		gomega.Expect(full).To(gomega.Equal("589ae29d-8ae3-4007-9c0b-65f11ff3355d"))
	})

	ginkgo.It("reports ambiguity rather than guessing", func() {
		projectsDir := ginkgo.GinkgoT().TempDir()
		now := time.Now()
		writeTranscript(projectsDir, "p", "aaaa1111-0000-0000-0000-000000000001", time.Minute, now)
		writeTranscript(projectsDir, "p", "aaaa1111-0000-0000-0000-000000000002", time.Minute, now)
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: projectsDir})
		_, ambiguous := reader.ResolveSessionID("aaaa1111")
		gomega.Expect(ambiguous).To(gomega.BeTrue())
	})

	ginkgo.It("reports a glob metacharacter as ambiguous rather than widening the read", func() {
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: ginkgo.GinkgoT().TempDir()})
		_, ambiguous := reader.ResolveSessionID("*")
		gomega.Expect(ambiguous).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("AgesRow", func() {
	ginkgo.It("marks a transcript past the stall bound quiet", func() {
		projectsDir := ginkgo.GinkgoT().TempDir()
		now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
		writeTranscript(projectsDir, "p", "aaaa1111-0000-0000-0000-000000000001", 40*time.Minute, now)
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: projectsDir, Now: func() time.Time { return now }})
		row := reader.AgesRow("aaaa1111-0000-0000-0000-000000000001")
		gomega.Expect(row.Verdict).To(gomega.Equal("quiet"))
		gomega.Expect(row.Human).To(gomega.Equal("40m ago"))
	})

	ginkgo.It("marks a fresh transcript active", func() {
		projectsDir := ginkgo.GinkgoT().TempDir()
		now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
		writeTranscript(projectsDir, "p", "aaaa1111-0000-0000-0000-000000000001", 30*time.Second, now)
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: projectsDir, Now: func() time.Time { return now }})
		gomega.Expect(reader.AgesRow("aaaa1111-0000-0000-0000-000000000001").Verdict).To(gomega.Equal("active"))
	})

	ginkgo.It("never reports an ambiguous id as quiet", func() {
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: ginkgo.GinkgoT().TempDir()})
		gomega.Expect(reader.AgesRow("*").Verdict).To(gomega.Equal("ambiguous"))
	})

	ginkgo.It("renders an absent transcript as no transcript, and quiet", func() {
		reader := transcriptage.New(transcriptage.Config{ProjectsDir: ginkgo.GinkgoT().TempDir()})
		row := reader.AgesRow("aaaa1111-0000-0000-0000-000000000001")
		gomega.Expect(row.Seconds).To(gomega.Equal("inf"))
		gomega.Expect(row.Human).To(gomega.Equal("no transcript"))
		// The reference derives the verdict from the age, and +Inf >= the stall bound,
		// so nothing written for a session reads as stale — never as active.
		gomega.Expect(row.Verdict).To(gomega.Equal("quiet"))
	})
})
