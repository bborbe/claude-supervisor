// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"encoding/json"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

type doc struct {
	LinkKeys []string `json:"link_keys"`
	Split    []struct {
		Label       string  `json:"label"`
		Text        string  `json:"text"`
		Frontmatter *string `json:"frontmatter"`
		Rest        string  `json:"rest"`
	} `json:"split_frontmatter"`
	Status []struct {
		Label    string `json:"label"`
		FM       string `json:"fm"`
		Expected string `json:"expected"`
	} `json:"frontmatter_status"`
	Links []struct {
		Label    string `json:"label"`
		FM       string `json:"fm"`
		Expected bool   `json:"expected"`
	} `json:"has_links"`
	Strip []struct {
		Label    string `json:"label"`
		FM       string `json:"fm"`
		Key      string `json:"key"`
		Expected string `json:"expected"`
	} `json:"strip_key"`
}

func loadDoc() doc {
	raw, err := os.ReadFile("testdata/frontmatter.json")
	Expect(err).To(BeNil())
	var d doc
	Expect(json.Unmarshal(raw, &d)).To(BeNil())
	return d
}

func TestFleetReset(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "fleet reset")
}

var _ = Describe("fleet-reset frontmatter parity", func() {
	It("carries the Python's link keys", func() {
		Expect(fleetreset.LinkKeys).To(Equal(loadDoc().LinkKeys))
	})

	It("agrees on split_frontmatter", func() {
		for _, c := range loadDoc().Split {
			fm, rest := fleetreset.SplitFrontmatter(c.Text)
			Expect(rest).To(Equal(c.Rest), c.Label)
			if c.Frontmatter == nil {
				Expect(fm).To(BeNil(), c.Label)
			} else {
				Expect(fm).NotTo(BeNil(), c.Label)
				Expect(*fm).To(Equal(*c.Frontmatter), c.Label)
			}
		}
	})

	It("agrees on frontmatter_status", func() {
		cases := loadDoc().Status
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
			Expect(fleetreset.FrontmatterStatus(c.FM)).To(Equal(c.Expected), c.Label)
		}
		Expect(len(distinct)).To(BeNumerically(">=", 3), "the fixture must discriminate")
	})

	It("agrees on has_links", func() {
		for _, c := range loadDoc().Links {
			Expect(fleetreset.HasLinks(c.FM)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on strip_key, including a prefix-similar key that must survive", func() {
		cases := loadDoc().Strip
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
			Expect(fleetreset.StripKey(c.FM, c.Key)).To(Equal(c.Expected), c.Label)
		}
		Expect(len(distinct)).To(BeNumerically(">=", 4), "the fixture must discriminate")
	})
})
