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

// Expected values captured from the Python (`_listed_blockers` /
// `_blocker_completed` / `blocked_by_of`).
var _ = ginkgo.Describe("flagged-rows blockers", func() {
	ginkgo.It("lists blocked_by names from both frontmatter shapes", func() {
		cases := []struct {
			block string
			want  []string
		}{
			{"blocked_by:\n  - \"[[A]]\"\n  - B\nstatus: x", []string{"[[A]]", "B"}},
			{"blocked_by: \"[[C]]\"", []string{"[[C]]"}},
			{"blocked_by: []", nil},
			{"blocked_by: [ ]", nil},
			{"status: y", nil},
			{"blocked_by:\n  - \"[[A]]\"\nnotindent: x", []string{"[[A]]"}},
			{"blocked_by: \n  - \"[[D]]\n  - 'E'\n", []string{"[[D]]", "E"}},
		}
		for _, tc := range cases {
			gomega.Expect(FlaggedListedBlockers(tc.block)).To(gomega.Equal(tc.want))
		}
	})

	ginkgo.It("resolves a blocker whose task file reads completed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "Done Task.md"),
			[]byte("---\nstatus: completed\n---\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "Open Task.md"),
			[]byte("---\nstatus: in_progress\n---\n"), 0o644)).To(gomega.Succeed())

		gomega.Expect(FlaggedBlockerCompleted("done task", dir)).To(gomega.BeTrue())
		gomega.Expect(FlaggedBlockerCompleted("open task", dir)).To(gomega.BeFalse())
		// [[ ]], a | alias, and case are all stripped.
		gomega.Expect(FlaggedBlockerCompleted("[[Done Task|alias]]", dir)).To(gomega.BeTrue())
		gomega.Expect(FlaggedBlockerCompleted("missing", dir)).To(gomega.BeFalse())
		gomega.Expect(FlaggedBlockerCompleted("x", filepath.Join(dir, "nope"))).
			To(gomega.BeFalse())
	})

	ginkgo.It("drops resolved blockers, keeps unverifiable ones, and does not resolve without a dir", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "Done Task.md"),
			[]byte("---\nstatus: completed\n---\n"), 0o644)).To(gomega.Succeed())
		block := "blocked_by:\n  - \"[[Done Task]]\"\n  - \"[[Still Open]]\"\nstatus: in_progress"

		gomega.Expect(FlaggedBlockedByOf(block, dir)).To(gomega.Equal([]string{"[[Still Open]]"}))
		// No dir: every listed blocker is returned unresolved.
		gomega.Expect(FlaggedBlockedByOf(block, "")).To(gomega.Equal(
			[]string{"[[Done Task]]", "[[Still Open]]"},
		))
	})
})
