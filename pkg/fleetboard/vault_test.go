// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("Slug", func() {
	ginkgo.It("lowercases, folds non-alphanumerics to dashes and trims them", func() {
		gomega.Expect(fleetboard.Slug("Fleet Manager")).To(gomega.Equal("fleet-manager"))
		gomega.Expect(fleetboard.Slug("a--b__c")).To(gomega.Equal("a-b-c"))
		gomega.Expect(fleetboard.Slug("")).To(gomega.Equal(""))
		gomega.Expect(fleetboard.Slug("--x--")).To(gomega.Equal("x"))
	})

	ginkgo.It("builds the branch-prefixed state slug", func() {
		gomega.Expect(fleetboard.SubjectSlug("Some Topic", "topic")).To(gomega.Equal("topic--some-topic"))
		gomega.Expect(fleetboard.SubjectSlug("A Goal", "goal")).To(gomega.Equal("goal--a-goal"))
	})
})

var _ = ginkgo.Describe("NameCandidates", func() {
	ginkgo.It("returns the bare and tier-stripped forms for a goal manager", func() {
		gomega.Expect(fleetboard.NameCandidates("X Goal Manager")).
			To(gomega.Equal([]string{"X Goal Manager", "X Goal", "X"}))
	})

	ginkgo.It("returns the bare and tier-stripped forms for a topic manager", func() {
		gomega.Expect(fleetboard.NameCandidates("X Topic Manager")).
			To(gomega.Equal([]string{"X Topic Manager", "X Topic", "X"}))
	})

	ginkgo.It("reduces the legacy bare manager form", func() {
		gomega.Expect(fleetboard.NameCandidates("X Manager")).
			To(gomega.Equal([]string{"X Manager", "X"}))
	})

	ginkgo.It("leaves a name with no manager suffix alone", func() {
		gomega.Expect(fleetboard.NameCandidates("boss")).To(gomega.Equal([]string{"boss"}))
	})
})

var _ = ginkgo.Describe("Frontmatter", func() {
	ginkgo.It("returns the block between the delimiters", func() {
		text := "---\nstatus: next\n---\nBody"
		gomega.Expect(fleetboard.Frontmatter(text)).To(gomega.Equal("\nstatus: next"))
	})

	ginkgo.It("returns empty when the page carries no frontmatter", func() {
		gomega.Expect(fleetboard.Frontmatter("# Title\nbody")).To(gomega.Equal(""))
		gomega.Expect(fleetboard.Frontmatter("---\nunterminated")).To(gomega.Equal(""))
	})
})

var _ = ginkgo.Describe("FrontmatterLinks", func() {
	fm := "\ngoals:\n    - '[[Goal One]]'\n    - '[[The controller''s cost fix]]'\nmanaged_by:\n    - '[[Topic X]]'\ncategory: tooling\n"

	ginkgo.It("reads the wikilink targets under a list key, unescaping apostrophes", func() {
		gomega.Expect(fleetboard.FrontmatterLinks(fm, "goals")).
			To(gomega.Equal([]string{"Goal One", "The controller's cost fix"}))
	})

	ginkgo.It("stops at the next key", func() {
		gomega.Expect(fleetboard.FrontmatterLinks(fm, "managed_by")).
			To(gomega.Equal([]string{"Topic X"}))
	})

	ginkgo.It("answers empty for an absent key", func() {
		gomega.Expect(fleetboard.FrontmatterLinks(fm, "themes")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("NormSessionName", func() {
	ginkgo.It("strips the registry decoration and casefolds", func() {
		gomega.Expect(fleetboard.NormSessionName("⚙ Some Task")).To(gomega.Equal("some task"))
		gomega.Expect(fleetboard.NormSessionName("  Two   Spaces  ")).To(gomega.Equal("two spaces"))
	})
})

var _ = ginkgo.Describe("MatchesOneTitle", func() {
	titles := map[string]string{
		"a renamed task's session becomes unaddressable": "A Renamed Task's Session Becomes Unaddressable",
		"another long title entirely":                    "Another Long Title Entirely",
		"boss":                                           "Boss",
	}

	ginkgo.It("matches an exact normalized title", func() {
		gomega.Expect(fleetboard.MatchesOneTitle("boss", titles)).To(gomega.BeTrue())
	})

	ginkgo.It("matches a unique prefix at or past the length floor", func() {
		gomega.Expect(fleetboard.MatchesOneTitle("a renamed task's sess", titles)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a short prefix even when it opens a title", func() {
		gomega.Expect(fleetboard.MatchesOneTitle("an", titles)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("PrefixTitle", func() {
	titles := map[string]string{
		"a renamed task's session becomes unaddressable": "A Renamed Task's Session Becomes Unaddressable",
	}

	ginkgo.It("names the single title a prefix identifies", func() {
		got, ok := fleetboard.PrefixTitle("a renamed task's sess", titles)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal("A Renamed Task's Session Becomes Unaddressable"))
	})

	ginkgo.It("refuses a short or empty prefix", func() {
		_, ok := fleetboard.PrefixTitle("a renamed", titles)
		gomega.Expect(ok).To(gomega.BeFalse())
		_, ok = fleetboard.PrefixTitle("", titles)
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})
