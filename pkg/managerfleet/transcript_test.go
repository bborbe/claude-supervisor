// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("the transcript age", func() {
	var (
		root string
		now  time.Time
	)

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		now = time.Unix(1796925600, 0)
	})

	// A missing transcript is the Python's `float("inf")`, which reads as stale.
	// Reporting it as age zero would make every unreadable session look alive.
	ginkgo.It("reports absent when there is no transcript", func() {
		_, ok := managerfleet.TranscriptAge(now, "missing-sid", root)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("measures the age from the transcript's own mtime", func() {
		dir := filepath.Join(root, "proj-a")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		path := filepath.Join(dir, "sid-1.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o644)).To(gomega.Succeed())
		written := now.Add(-90 * time.Minute)
		gomega.Expect(os.Chtimes(path, written, written)).To(gomega.Succeed())

		age, ok := managerfleet.TranscriptAge(now, "sid-1", root)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(90 * time.Minute))
	})

	// A resumed session has one transcript per project dir it ran in. The live one
	// is the newest; grading the older one would report a busy session as stale.
	ginkgo.It("picks the newest transcript of a resumed session", func() {
		old := filepath.Join(root, "proj-old")
		newer := filepath.Join(root, "proj-new")
		for _, d := range []string{old, newer} {
			gomega.Expect(os.MkdirAll(d, 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(d, "sid-2.jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
		}
		older := now.Add(-3 * time.Hour)
		recent := now.Add(-2 * time.Minute)
		gomega.Expect(os.Chtimes(filepath.Join(old, "sid-2.jsonl"), older, older)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(filepath.Join(newer, "sid-2.jsonl"), recent, recent)).To(gomega.Succeed())

		age, ok := managerfleet.TranscriptAge(now, "sid-2", root)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(age).To(gomega.Equal(2 * time.Minute))
	})
})
