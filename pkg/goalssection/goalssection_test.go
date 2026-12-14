// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalssection_test

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalssection"
)

func TestGoalsSection(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Goals Section Suite")
}

var _ = ginkgo.Describe("Section", func() {
	ginkgo.It("returns the lines under the Goals heading", func() {
		text := `# Title
Intro prose.
## Goals
- [[One]]
- [[Two]]
## Progress
- something else
`
		gomega.Expect(goalssection.Section(text)).To(gomega.Equal([]string{"- [[One]]", "- [[Two]]"}))
	})

	ginkgo.It("keeps a level-3 subsection inside the section", func() {
		text := `## Goals
- [[Intro Goal]]
### Lever A
- [[A1]]
### Lever B
- [[B1]]
## Next
- [[Nope]]
`
		// The subsection heading is skipped but does NOT end the section, so its goals
		// are still inside.
		gomega.Expect(goalssection.Section(text)).To(gomega.Equal([]string{
			"- [[Intro Goal]]", "- [[A1]]", "- [[B1]]",
		}))
	})

	ginkgo.It("ends the section at a level-1 heading", func() {
		text := "## Goals\n- [[One]]\n# Progress\n- [[Two]]\n"
		gomega.Expect(goalssection.Section(text)).To(gomega.Equal([]string{"- [[One]]"}))
	})

	ginkgo.It("declares nothing when the page carries no Goals heading", func() {
		gomega.Expect(goalssection.Section("## Impact\n- [[One]]\n")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("Declares", func() {
	ginkgo.It("matches a bullet whose first wikilink is the goal", func() {
		text := "## Goals\n- [[My Goal]] — added 2026-01-01\n"
		gomega.Expect(goalssection.Declares(text, "My Goal")).To(gomega.BeTrue())
	})

	ginkgo.It("matches case-insensitively, as Obsidian resolves links", func() {
		text := "## Goals\n- [[my goal]]\n"
		gomega.Expect(goalssection.Declares(text, "My Goal")).To(gomega.BeTrue())
	})

	ginkgo.It("ignores a prose retraction inside the section", func() {
		text := "## Goals\nRemoved [[My Goal]] on 2026-02-02.\n"
		gomega.Expect(goalssection.Declares(text, "My Goal")).To(gomega.BeFalse())
	})

	ginkgo.It("counts only the first link on a bullet", func() {
		text := "## Goals\n- [[Other Goal]] — see also [[My Goal]]\n"
		gomega.Expect(goalssection.Declares(text, "My Goal")).To(gomega.BeFalse())
	})

	ginkgo.It("strips a pipe alias and a heading anchor from the target", func() {
		gomega.Expect(goalssection.Declares("## Goals\n- [[My Goal|alias]]\n", "My Goal")).To(gomega.BeTrue())
		gomega.Expect(goalssection.Declares("## Goals\n- [[My Goal#Section]]\n", "My Goal")).To(gomega.BeTrue())
	})

	ginkgo.It("ignores a link outside the Goals section", func() {
		gomega.Expect(goalssection.Declares("# Progress\n- [[My Goal]]\n", "My Goal")).To(gomega.BeFalse())
	})
})
