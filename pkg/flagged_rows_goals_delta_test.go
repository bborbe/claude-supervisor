// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"regexp"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// retiredPythonGoalLink is `goals_of`'s match, retired from production code and
// kept here only so the eligibility delta is pinned as a test rather than as
// prose: the same rows are run through both predicates and the difference is
// asserted per shape.
var retiredPythonGoalLink = regexp.MustCompile(`\[\[([^\]|#]+)\]\]`)

var _ = ginkgo.Describe("flagged-rows goals_of eligibility delta", func() {
	ginkgo.DescribeTable("a shape the Python dropped now resolves",
		func(block string, wantNew []string) {
			// Before: the retired match finds nothing in the same block.
			gomega.Expect(retiredPythonGoalLink.FindAllStringSubmatch(block, -1)).To(gomega.BeEmpty())
			// After: the resolver names the page.
			gomega.Expect(FlaggedGoalsOf(block)).To(gomega.Equal(wantNew))
		},
		ginkgo.Entry("alias", "goals:\n  - \"[[B|alias]]\"\n", []string{"B"}),
		ginkgo.Entry("heading", "goals:\n  - \"[[E#heading]]\"\n", []string{"E"}),
		ginkgo.Entry("bare item", "goals:\n  - bare-item\n", []string{"bare-item"}),
	)

	// The control: the retired match still fires on a plain wikilink, so the
	// table above is a real delta and not a blind probe, and both predicates agree
	// where the Python was already correct.
	ginkgo.It("leaves a plain wikilink unchanged", func() {
		block := "goals:\n  - \"[[Plain]]\"\n"
		gomega.Expect(retiredPythonGoalLink.FindAllStringSubmatch(block, -1)).To(gomega.HaveLen(1))
		gomega.Expect(FlaggedGoalsOf(block)).To(gomega.Equal([]string{"Plain"}))
	})
})
