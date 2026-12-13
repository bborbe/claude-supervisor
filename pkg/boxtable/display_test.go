// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package boxtable_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/boxtable"
)

func TestBoxTable(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "box-table helpers")
}

var _ = ginkgo.Describe("the display layer", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			CWidth []struct {
				In  string `json:"in"`
				Out int    `json:"out"`
			} `json:"cwidth"`
			StripOSC8 []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"strip_osc8"`
			DWidth []struct {
				In  string `json:"in"`
				Out int    `json:"out"`
			} `json:"dwidth"`
			OSC8 []struct {
				Text string `json:"text"`
				URL  string `json:"url"`
				Out  string `json:"out"`
			} `json:"osc8"`
			Rule []struct {
				Left   string `json:"left"`
				Mid    string `json:"mid"`
				Right  string `json:"right"`
				Widths []int  `json:"widths"`
				Out    string `json:"out"`
			} `json:"rule"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.CWidth).NotTo(gomega.BeEmpty())

		// ⚠️ Assert the spread first: a width fixture where every case is 1 would pass against a
		// port that just returns the rune count.
		spread := map[int]struct{}{}
		for _, c := range fixture.CWidth {
			spread[c.Out] = struct{}{}
			runes := []rune(c.In)
			gomega.Expect(runes).To(gomega.HaveLen(1), "case %q is not one character", c.In)
			gomega.Expect(boxtable.CharWidth(runes[0])).To(gomega.Equal(c.Out), "cwidth(%q)", c.In)
		}
		gomega.Expect(len(spread)).To(gomega.BeNumerically(">", 1), "the cwidth fixture must not be constant")

		for _, c := range fixture.StripOSC8 {
			gomega.Expect(boxtable.StripOSC8(c.In)).To(gomega.Equal(c.Out), "strip_osc8(%q)", c.In)
		}
		for _, c := range fixture.DWidth {
			gomega.Expect(boxtable.DisplayWidth(c.In)).To(gomega.Equal(c.Out), "dwidth(%q)", c.In)
		}
		for _, c := range fixture.OSC8 {
			gomega.Expect(boxtable.OSC8(c.Text, c.URL)).To(gomega.Equal(c.Out), "osc8(%q,%q)", c.Text, c.URL)
		}
		for _, c := range fixture.Rule {
			gomega.Expect(boxtable.Rule(c.Left, c.Mid, c.Right, c.Widths)).To(gomega.Equal(c.Out), "rule(%v)", c.Widths)
		}
	})
})

var _ = ginkgo.Describe("the table builder", func() {
	ginkgo.It("pads to the width and truncates with one cell reserved for the ellipsis", func() {
		gomega.Expect(boxtable.Fmt("ab", 4, "")).To(gomega.Equal("ab  "))
		gomega.Expect(boxtable.Fmt("abcdef", 4, "")).To(gomega.Equal("abc…"))
		// Wide characters: two CJK glyphs are 4 cells, so width 4 needs no padding.
		gomega.Expect(boxtable.Fmt("中文", 4, "")).To(gomega.Equal("中文"))
	})

	ginkgo.It("keeps the padding outside the hyperlink", func() {
		got := boxtable.Fmt("ab", 4, "http://x")
		gomega.Expect(got).To(gomega.HaveSuffix("  "), "padding stays outside the escape")
		gomega.Expect(got).To(gomega.ContainSubstring("http://x"))
		gomega.Expect(boxtable.DisplayWidth(got)).To(gomega.Equal(4), "the escapes cost no width")
	})

	ginkgo.It("joins cells with the box-drawing bar", func() {
		first := "http://jump"
		line := boxtable.Line([]string{"a", "b"}, []int{1, 1}, &first,
			func(string) string { return "" })
		gomega.Expect(line).To(gomega.HavePrefix("│ "))
		gomega.Expect(line).To(gomega.HaveSuffix(" │"))
		gomega.Expect(line).To(gomega.ContainSubstring("http://jump"))
	})
})
