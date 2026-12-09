// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expected values below are captured from the Python this slice ports:
//
//	python3 -c 'import importlib.util; ... open-queue.py ...'
//
// which printed, for the same samples:
//
//	'page_type: goal\nstatus: in_progress' | 'goal' | 'in_progress' | None
//	'' | None | None | None
//	'phase:\nstatus: in_progress' | None | 'in_progress' | ''
//	'manager_launcher: "cc-x"' | None | None | None
//
// The one difference is Python's `None` for an ABSENT key, which the Go port
// reports as "" — every caller in flagged-rows.py reads it through `or ""`, so
// the two agree on the value that reaches the predicate.
var _ = ginkgo.Describe("flagged-rows block parsing", func() {
	ginkgo.It("extracts the frontmatter block exactly like open-queue.frontmatter", func() {
		cases := []struct{ text, block string }{
			{"---\npage_type: goal\nstatus: in_progress\n---\nbody\n", "page_type: goal\nstatus: in_progress"},
			{"no frontmatter", ""},
			{"---\nphase:\nstatus: in_progress\n---\n", "phase:\nstatus: in_progress"},
			{"---\nmanager_launcher: \"cc-x\"\n---\n", "manager_launcher: \"cc-x\""},
		}
		for _, tc := range cases {
			gomega.Expect(FlaggedFrontmatter(tc.text)).To(gomega.Equal(tc.block))
		}
	})

	ginkgo.It("reads a scalar field exactly like open-queue.field", func() {
		block := "page_type: goal\nstatus: in_progress"
		gomega.Expect(FlaggedField(block, "page_type")).To(gomega.Equal("goal"))
		gomega.Expect(FlaggedField(block, "status")).To(gomega.Equal("in_progress"))
		// Absent key: Python returns None, the port returns "".
		gomega.Expect(FlaggedField(block, "phase")).To(gomega.Equal(""))

		// An empty `phase:` captures "" (never the next line) — the [ \t] class.
		emptyPhase := "phase:\nstatus: in_progress"
		gomega.Expect(FlaggedField(emptyPhase, "phase")).To(gomega.Equal(""))
		gomega.Expect(FlaggedField(emptyPhase, "status")).To(gomega.Equal("in_progress"))

		// A quoted scalar is unwrapped.
		gomega.Expect(FlaggedField(`manager_launcher: "cc-x"`, "manager_launcher")).
			To(gomega.Equal("cc-x"))
	})

	ginkgo.It("returns the declared page_type only when it is a known kind", func() {
		gomega.Expect(FlaggedPageType("page_type: goal", "task")).To(gomega.Equal("goal"))
		gomega.Expect(FlaggedPageType("page_type: topic", "task")).To(gomega.Equal("topic"))
		// An unknown or absent page_type falls back to the caller's kind.
		gomega.Expect(FlaggedPageType("page_type: bogus", "task")).To(gomega.Equal("task"))
		gomega.Expect(FlaggedPageType("status: in_progress", "goal")).To(gomega.Equal("goal"))
	})

	ginkgo.It("reads a page's block, or \"\" when the file cannot be read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(dir, "p.md")
		gomega.Expect(os.WriteFile(page, []byte("---\npage_type: goal\n---\nbody\n"), 0o644)).
			To(gomega.Succeed())
		gomega.Expect(FlaggedReadBlock(page)).To(gomega.Equal("page_type: goal"))
		gomega.Expect(FlaggedReadBlock(filepath.Join(dir, "missing.md"))).To(gomega.Equal(""))
	})
})
