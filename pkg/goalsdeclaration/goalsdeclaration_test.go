// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalsdeclaration_test

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

func TestGoalsDeclaration(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Goals Declaration Suite")
}

var _ = ginkgo.Describe("GoalNames", func() {
	ginkgo.DescribeTable("every shape the vault writes",
		func(frontmatter string, expected []string) {
			gomega.Expect(goalsdeclaration.GoalNames(frontmatter)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("a block list of wikilinks",
			"goals:\n    - '[[X]]'\n    - '[[Y]]'", []string{"X", "Y"}),
		ginkgo.Entry("a block list of bare items, the shape the old readers dropped",
			"goals:\n    - X\n    - Y", []string{"X", "Y"}),
		ginkgo.Entry("a nested list-of-list",
			"goals:\n    - - X", []string{"X"}),
		ginkgo.Entry("a nested list-of-list of wikilinks",
			"goals:\n    - - '[[X]]'", []string{"X"}),
		ginkgo.Entry("an inline scalar", "goals: X", []string{"X"}),
		ginkgo.Entry("an inline flow list",
			"goals: ['[[X]]', 'Y']", []string{"X", "Y"}),
		ginkgo.Entry("an inline nested list holding one link",
			"goals: [[X]]", []string{"X"}),
		ginkgo.Entry("two inline links side by side",
			"goals: [[A]] [[B]]", []string{"A", "B"}),
		ginkgo.Entry("a quoted flow item carrying its own comma",
			"goals: ['[[Digest Watcher Judges File Arrival, So a Late-Landing Digest Trips a False Report on a Timely Round]]']",
			[]string{"Digest Watcher Judges File Arrival, So a Late-Landing Digest Trips a False Report on a Timely Round"}),
		ginkgo.Entry("a bare scalar carrying a comma is ONE name",
			"goals: A, B", []string{"A, B"}),
		ginkgo.Entry("an apostrophe inside a name is punctuation, not a quote",
			"goals: The Manager Loop's Coverage Step", []string{"The Manager Loop's Coverage Step"}),
		ginkgo.Entry("a wikilink heading is split to the page",
			"goals:\n    - '[[Page#Heading]]'", []string{"Page"}),
		ginkgo.Entry("a bare name carrying a hash is not truncated",
			"goals:\n    - A#B", []string{"A#B"}),
		ginkgo.Entry("a name that begins with a hyphen survives",
			"goals:\n    - -x", []string{"-x"}),
		ginkgo.Entry("an inline comment is dropped",
			"goals:\n    - '[[X]]' # note", []string{"X"}),
		ginkgo.Entry("a full-line comment inside the block is dropped, not a terminator",
			"goals:\n    - X\n    # note\n    - Y", []string{"X", "Y"}),
		ginkgo.Entry("a blank line between the key and its items does not end the block",
			"goals:\n\n    - X", []string{"X"}),
		ginkgo.Entry("YAML's doubled apostrophe is unescaped",
			"goals:\n    - '[[Bob''s goal]]'", []string{"Bob's goal"}),
		ginkgo.Entry("duplicates collapse",
			"goals:\n    - X\n    - X", []string{"X"}),
		ginkgo.Entry("an item spelling emptiness is not a phantom name",
			"goals:\n    - '[]'", nil),
		ginkgo.Entry("the key with no value declares nothing", "goals:", nil),
		ginkgo.Entry("an empty flow list declares nothing", "goals: []", nil),
		ginkgo.Entry("null declares nothing", "goals: null", nil),
		ginkgo.Entry("NULL declares nothing case-insensitively", "goals: NULL", nil),
		ginkgo.Entry("a tilde declares nothing", "goals: ~", nil),
		ginkgo.Entry("an empty flow list with a trailing comment declares nothing",
			"goals: [] # note", nil),
		ginkgo.Entry("a page without the key declares nothing", "title: x\nstatus: next", nil),
		ginkgo.Entry("empty frontmatter declares nothing", "", nil),
	)

	ginkgo.It("reads a frontmatter block that carries its own --- delimiters", func() {
		frontmatter := "---\ngoals:\n    - '[[X]]'\nphase: planning\n---"
		gomega.Expect(goalsdeclaration.GoalNames(frontmatter)).To(gomega.Equal([]string{"X"}))
	})

	ginkgo.It("stops the block at the next frontmatter key", func() {
		frontmatter := "goals:\n    - X\nstatus: in_progress\n    - Y"
		gomega.Expect(goalsdeclaration.GoalNames(frontmatter)).To(gomega.Equal([]string{"X"}))
	})

	ginkgo.It("keeps file order", func() {
		frontmatter := "goals:\n    - C\n    - A\n    - B"
		gomega.Expect(goalsdeclaration.GoalNames(frontmatter)).To(gomega.Equal([]string{"C", "A", "B"}))
	})
})

var _ = ginkgo.Describe("GoalNamesFromEntries", func() {
	ginkgo.DescribeTable("the raw entries vault-api's row projection carries",
		func(entries []string, expected []string) {
			gomega.Expect(goalsdeclaration.GoalNamesFromEntries(entries)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("wikilink entries lose their brackets",
			[]string{"[[X]]", "[[Y]]"}, []string{"X", "Y"}),
		ginkgo.Entry("bare entries stay names",
			[]string{"X", "Y"}, []string{"X", "Y"}),
		ginkgo.Entry("a wikilink alias names the page before the pipe",
			[]string{"[[Page|alias]]"}, []string{"Page"}),
		ginkgo.Entry("a wikilink heading names the page before the hash",
			[]string{"[[Page#Heading]]"}, []string{"Page"}),
		ginkgo.Entry("a bare name carrying a pipe or hash is a name",
			[]string{"A|B", "C#D"}, []string{"A|B", "C#D"}),
		ginkgo.Entry("quoted entries lose their quotes",
			[]string{"'[[X]]'", `"Y"`}, []string{"X", "Y"}),
		ginkgo.Entry("a list marker is stripped",
			[]string{"- X"}, []string{"X"}),
		ginkgo.Entry("duplicates collapse in order",
			[]string{"[[X]]", "X", "[[Y]]"}, []string{"X", "Y"}),
		ginkgo.Entry("an item spelling emptiness is not a phantom name",
			[]string{"[]", "null", "", "~"}, nil),
		ginkgo.Entry("no entries declares nothing", []string{}, nil),
	)
})
