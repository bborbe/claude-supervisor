// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// phasePreconditionSuite pins the three verdicts and the boundaries between them, so the
// parity fixture run is not the only evidence a branch still behaves.

var _ = ginkgo.Describe("phase-precondition", func() {
	block := func(text string) *string {
		found := PhasePreconditionFrontmatter("---\n" + text + "---\n\nbody\n")
		gomega.Expect(found).NotTo(gomega.BeNil())
		return found
	}

	ginkgo.DescribeTable("verdict",
		func(frontmatter, branch, wantVerdict, wantPhase string) {
			verdict, phase := PhasePreconditionVerdict(block(frontmatter), branch)
			gomega.Expect(verdict).To(gomega.Equal(wantVerdict))
			gomega.Expect(phase).To(gomega.Equal(wantPhase))
		},
		ginkgo.Entry("execution arms", "phase: execution\n", "goal", "arm", "execution"),
		ginkgo.Entry("operator-flagged todo runs the gate",
			"phase: todo\nflag: true\nflag_set_by: operator\n", "goal", "run-gate", "todo"),
		ginkgo.Entry("operator-flagged planning runs the gate",
			"phase: planning\nflag: true\nflag_set_by: operator\n", "topic", "run-gate", "planning"),
		ginkgo.Entry("agent-flagged todo refuses",
			"phase: todo\nflag: true\nflag_set_by: agent\n", "goal", "refuse", "todo"),
		ginkgo.Entry("unflagged todo refuses", "phase: todo\n", "goal", "refuse", "todo"),
		ginkgo.Entry("absent phase refuses",
			"flag: true\nflag_set_by: operator\n", "goal", "refuse", ""),
		ginkgo.Entry("terminal phase refuses", "phase: done\n", "goal", "refuse", "done"),
	)

	ginkgo.It("refuses an unreadable page", func() {
		verdict, phase := PhasePreconditionVerdict(nil, "goal")
		gomega.Expect(verdict).To(gomega.Equal(PhasePreconditionRefuse))
		gomega.Expect(phase).To(gomega.BeEmpty())
	})

	ginkgo.It("reads a quoted phase and strips an inline comment", func() {
		verdict, _ := PhasePreconditionVerdict(block("phase: \"execution\"\n"), "goal")
		gomega.Expect(verdict).To(gomega.Equal(PhasePreconditionArm))
		verdict, _ = PhasePreconditionVerdict(block("phase: execution  # shipped\n"), "goal")
		gomega.Expect(verdict).To(gomega.Equal(PhasePreconditionArm))
	})

	ginkgo.It("returns nil when there is no frontmatter", func() {
		gomega.Expect(PhasePreconditionFrontmatter("# Subject\n\nbody\n")).To(gomega.BeNil())
		gomega.Expect(PhasePreconditionFrontmatter("---\nphase: execution\n")).To(gomega.BeNil())
	})
})
