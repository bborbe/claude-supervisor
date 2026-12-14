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

var _ = Describe("ScanPane and Sweep", func() {
	It("gives THREE answers, never two", func() {
		Expect(menufooter.ScanPane([]string{"Enter to select"}, true)).To(Equal(menufooter.HasFooter))
		Expect(menufooter.ScanPane([]string{"nothing"}, true)).To(Equal(menufooter.NoFooter))
		Expect(menufooter.ScanPane(nil, false)).To(Equal(menufooter.Unreadable),
			"an unreadable screen is not proven footer-free")
	})

	It("refuses a nil pane list rather than sweeping nothing", func() {
		rows, unreadable, ok := menufooter.Sweep(nil, func(string) ([]string, bool) {
			return nil, false
		})
		Expect(ok).To(BeFalse(), "an empty sweep and a broken mux socket render identically")
		Expect(rows).To(BeNil())
		Expect(unreadable).To(Equal(0))
	})

	It("counts unreadable panes separately from footer-free ones", func() {
		panes := []menufooter.SweepRow{
			{SessionID: "a", PaneID: "1"}, {SessionID: "b", PaneID: "2"},
		}
		rows, unreadable, ok := menufooter.Sweep(panes, func(id string) ([]string, bool) {
			if id == "2" {
				return nil, false
			}
			return []string{"nothing"}, true
		})
		Expect(ok).To(BeTrue())
		Expect(rows).To(HaveLen(2))
		Expect(unreadable).To(Equal(1))
		Expect(rows[0].Footer).To(Equal(menufooter.NoFooter))
		Expect(rows[1].Footer).To(Equal(menufooter.Unreadable))
	})
})

var _ = Describe("SelfTest", func() {
	It("passes all four controls", func() {
		ok, lines := menufooter.SelfTest()
		Expect(ok).To(BeTrue())
		Expect(lines).To(HaveLen(4))
		Expect(lines[0]).To(ContainSubstring("(must be True)"))
		Expect(lines[1]).To(ContainSubstring("(must be False)"))
		Expect(lines[2]).To(ContainSubstring("mid-line token"))
		Expect(lines[3]).To(ContainSubstring("empty screen"))
	})

	It("agrees with the Python's verdict on the same controls", func() {
		// The four lines are byte-comparable to the Python's own output, so a port that
		// inverted one control would show up here rather than passing silently.
		ok, lines := menufooter.SelfTest()
		Expect(ok).To(BeTrue())
		Expect(lines[0]).To(ContainSubstring("-> True"))
		Expect(lines[1]).To(ContainSubstring("-> False"))
		Expect(lines[2]).To(ContainSubstring("-> False"))
		Expect(lines[3]).To(ContainSubstring("-> False"))
	})
})
