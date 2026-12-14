// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menufooter_test

import (
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/menufooter"
)

var _ = Describe("menu footer", func() {
	It("agrees with the Python on every strip_glyphs case", func() {
		raw, err := os.ReadFile("testdata/strip_glyphs.json")
		Expect(err).To(BeNil())
		var cases []struct {
			In  *string `json:"in"`
			Out string  `json:"out"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 7))
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Out] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 6), "the fixture must discriminate")
		for _, c := range cases {
			in := ""
			if c.In != nil {
				in = *c.In
			}
			Expect(menufooter.StripGlyphs(in)).To(Equal(c.Out))
		}
	})

	It("agrees with the Python on every footer_in_lines case", func() {
		raw, err := os.ReadFile("testdata/footer_in_lines.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label    string   `json:"label"`
			Lines    []string `json:"lines"`
			Expected bool     `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		for _, c := range cases {
			Expect(menufooter.FooterInLines(c.Lines)).To(Equal(c.Expected), c.Label)
		}
	})

	It("does not report a footer on prose that merely contains the phrase", func() {
		// ⚠️ The one assertion this whole instrument exists for: a containment test
		// reports a footer here, and that false positive makes a working pane read as
		// a modal.
		Expect(menufooter.FooterInLines([]string{"please press Enter to select"})).To(BeFalse())
		Expect(menufooter.FooterInLines([]string{"  Enter to select"})).To(BeFalse(),
			"an indented line does not BEGIN with the token")
		Expect(menufooter.FooterInLines([]string{menufooter.NeverAToken})).To(BeFalse())
		Expect(menufooter.FooterInLines([]string{"Enter to select"})).To(BeTrue())
	})
})
