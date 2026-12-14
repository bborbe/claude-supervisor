// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package inbox_test

import (
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/inbox"
)

func load[T any](path string) []T {
	raw, err := os.ReadFile(path)
	Expect(err).To(BeNil())
	var out []T
	Expect(json.Unmarshal(raw, &out)).To(BeNil())
	return out
}

var _ = Describe("inbox", func() {
	It("agrees with the Python on every parse case", func() {
		cases := load[struct {
			Label string         `json:"label"`
			Text  string         `json:"text"`
			FM    map[string]any `json:"fm"`
			Body  string         `json:"body"`
		}]("testdata/parse.json")
		for _, c := range cases {
			fm, body := inbox.Parse(c.Text)
			// `_approved` is a flag_provenance verdict, not a frontmatter field: compare
			// the declared keys only, which is what Parse is responsible for.
			declared := map[string]string{}
			for key, value := range c.FM {
				if key == "_approved" {
					continue
				}
				if text, ok := value.(string); ok {
					declared[key] = text
				}
			}
			Expect(fm).To(Equal(declared), c.Label)
			Expect(body).To(Equal(c.Body), c.Label)
		}
	})

	It("folds a block list into the same shape an inline list yields", func() {
		fm, _ := inbox.Parse("---\ntopics:\n  - '[[A]]'\n  - '[[B]]'\n---\n")
		// ⚠️ The wikilink BRACKETS are kept: the Python strips only quotes. My first
		// expectation said "A, B" and was wrong — the fixture is the authority.
		Expect(fm["topics"]).To(Equal("[[A]], [[B]]"),
			"a block list folds to the same comma-joined shape an inline list yields")
	})

	It("agrees with the Python on every names case", func() {
		cases := load[struct {
			Raw string   `json:"raw"`
			Out []string `json:"out"`
		}]("testdata/names.json")
		for _, c := range cases {
			Expect(inbox.Names(c.Raw)).To(Equal(c.Out), c.Raw)
		}
	})

	It("agrees with the Python on every why_it_matters case", func() {
		cases := load[struct {
			Label string `json:"label"`
			Body  string `json:"body"`
			Out   string `json:"out"`
		}]("testdata/why.json")
		for _, c := range cases {
			Expect(inbox.WhyItMatters(c.Body)).To(Equal(c.Out), c.Label)
		}
	})
})

var _ = Describe("Slug", func() {
	It("agrees with the Python on every case", func() {
		cases := load[struct {
			In  string `json:"in"`
			Out string `json:"out"`
		}]("testdata/slug.json")
		Expect(len(cases)).To(BeNumerically(">=", 8))
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Out] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7), "the fixture must discriminate")
		for _, c := range cases {
			Expect(inbox.Slug(c.In)).To(Equal(c.Out), c.In)
		}
	})

	It("strips non-ASCII, matching the Python's [^a-z0-9] class", func() {
		// ⚠️ A slug is a JOIN KEY across three tools; a second spelling silently fails
		// to match the rows the others wrote.
		Expect(inbox.Slug("Ünïcode")).To(Equal("n-code"))
	})
})
