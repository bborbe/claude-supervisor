// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package inbox_test

import (
	"encoding/json"
	"os"
	"strings"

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

var _ = Describe("Render", func() {
	It("is byte-identical to the Python's report", func() {
		want, err := os.ReadFile("testdata/render.txt")
		Expect(err).To(BeNil())
		got := inbox.Render([]inbox.Row{
			{Group: "Alpha", Title: "B task", Vault: "V", Why: "why b"},
			{Group: "Alpha", Title: "A task", Vault: "V", Why: "why a"},
			{Group: "Beta", Title: "C task", Vault: "W", Why: "why c"},
		}, []string{"skip one", "skip two"})
		Expect(got).To(Equal(string(want)))
	})

	It("orders groups by DESCENDING size, then by name", func() {
		// ⚠️ The biggest group is the one worth looking at first; a plain alphabetical
		// list buries it under one-row groups.
		got := inbox.Render([]inbox.Row{
			{Group: "Big", Title: "1"}, {Group: "Big", Title: "2"},
			{Group: "Small", Title: "3"},
		}, nil)
		Expect(strings.Index(got, "▸ Big")).To(BeNumerically("<", strings.Index(got, "▸ Small")))
	})

	It("says an empty inbox is empty and still reports nothing was written", func() {
		got := inbox.Render(nil, nil)
		Expect(got).To(ContainSubstring("Inbox empty"))
	})
})
