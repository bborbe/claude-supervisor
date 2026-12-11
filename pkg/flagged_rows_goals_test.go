// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The Python's `goals_of` dropped an aliased (`[[X|alias]]`) and a heading
// (`[[X#heading]]`) wikilink, and never read the bare-item list shape. This
// resolver admits all three. The change is deliberate: the port shipped the drop
// as a pinned gap, and these three shapes are the behaviour difference it now
// pins. The plain-wikilink entry is the control — it must keep resolving, so the
// table cannot pass on an empty fixture.
var _ = ginkgo.Describe("flagged-rows goals_of", func() {
	ginkgo.DescribeTable("resolves every declared goal shape to its bare name",
		func(block string, want []string) {
			gomega.Expect(FlaggedGoalsOf(block)).To(gomega.Equal(want))
		},
		ginkgo.Entry("plain wikilink (control)", "goals:\n  - \"[[Plain]]\"\n", []string{"Plain"}),
		ginkgo.Entry(
			"aliased wikilink resolves to its page",
			"goals:\n  - \"[[A]]\"\n  - \"[[B|alias]]\"\nstatus: x",
			[]string{"A", "B"},
		),
		ginkgo.Entry("heading wikilink resolves to its page", "goals:\n  - \"[[E#heading]]\"\n", []string{"E"}),
		ginkgo.Entry("bare item resolves", "goals:\n  - bare-item\n  - \"[[D]]\"\n", []string{"bare-item", "D"}),
		ginkgo.Entry("inline single wikilink", "goals: [[C]]\nstatus: y", []string{"C"}),
		ginkgo.Entry("absent key", "no goals here", []string{}),
	)
})
