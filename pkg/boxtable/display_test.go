// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package boxtable_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

var _ = ginkgo.Describe("the whole box", func() {
	ginkgo.It("draws four rules and never links the header", func() {
		doc := boxtable.Doc{
			Header: []string{"Name", "State"},
			Rows:   [][]string{{"a", "idle"}, {"b", "busy"}},
			Widths: []int{6, 6},
		}
		out := boxtable.Render(doc, true, func(string) string { return "http://jump" },
			func(string) string { return "http://cell" })
		lines := strings.Split(out, "\n")
		gomega.Expect(lines).To(gomega.HaveLen(6), "top rule, header, mid rule, 2 rows, bottom rule")
		gomega.Expect(lines[0]).To(gomega.HavePrefix("┌"))
		gomega.Expect(lines[5]).To(gomega.HavePrefix("└"))
		// The header carries no link even though link=true.
		gomega.Expect(lines[1]).NotTo(gomega.ContainSubstring("http"))
		gomega.Expect(lines[3]).To(gomega.ContainSubstring("http://cell"))
	})

	ginkgo.It("defaults the widths to 20 per column", func() {
		out := boxtable.Render(boxtable.Doc{Header: []string{"A"}, Rows: [][]string{{"x"}}},
			false, nil, nil)
		gomega.Expect(out).To(gomega.ContainSubstring(strings.Repeat("─", 22)))
	})
})

var _ = ginkgo.Describe("the link policy", func() {
	ginkgo.It("turns links off for every documented value and leaves them on otherwise", func() {
		for _, off := range []string{"1", "true", "TRUE", " yes ", "on"} {
			v := off
			gomega.Expect(boxtable.LinksEnabled(func(string) string { return v })).To(
				gomega.BeFalse(), "%q must disable links", off)
		}
		for _, on := range []string{"", "0", "false", "no", "off"} {
			v := on
			gomega.Expect(boxtable.LinksEnabled(func(string) string { return v })).To(
				gomega.BeTrue(), "%q must leave links on", on)
		}
	})

	ginkgo.It("links only a cell that is exactly a [sid8] token", func() {
		jump := func(sid string) string { return "http://jump/" + sid }
		gomega.Expect(boxtable.CellURL("[abc123]", true, jump)).To(gomega.Equal("http://jump/abc123"))
		gomega.Expect(boxtable.CellURL("  [abc123]  ", true, jump)).To(gomega.Equal("http://jump/abc123"))
		// A substring is not a token.
		gomega.Expect(boxtable.CellURL("see [abc123] here", true, jump)).To(gomega.BeEmpty())
		gomega.Expect(boxtable.CellURL("a name", true, jump)).To(gomega.BeEmpty())
		gomega.Expect(boxtable.CellURL("[abc123]", false, jump)).To(gomega.BeEmpty(), "link=false wins")
	})
})

var _ = ginkgo.Describe("the resolver seams", func() {
	ginkgo.It("appends WezTerm's dir to PATH only when it exists", func() {
		present := boxtable.ChildEnv(map[string]string{"PATH": "/usr/bin"}, func(string) bool { return true })
		gomega.Expect(present["PATH"]).To(gomega.HavePrefix("/usr/bin:"))
		gomega.Expect(present["PATH"]).To(gomega.ContainSubstring("WezTerm"))

		absent := boxtable.ChildEnv(map[string]string{"PATH": "/usr/bin"}, func(string) bool { return false })
		gomega.Expect(absent["PATH"]).To(gomega.Equal("/usr/bin"))

		// A missing PATH must not gain a leading separator.
		empty := boxtable.ChildEnv(map[string]string{}, func(string) bool { return true })
		gomega.Expect(empty["PATH"]).NotTo(gomega.HavePrefix(":"))
	})

	ginkgo.It("never guesses between two sessions sharing a prefix", func() {
		rows := []boxtable.SessionPane{
			{SessionID: "abc1", Pane: "p1"},
			{SessionID: "abc2", Pane: "p2"},
		}
		gomega.Expect(boxtable.PaneFor(rows, "abc")).To(gomega.BeEmpty(), "ambiguous prefix")
		gomega.Expect(boxtable.PaneFor(rows, "abc1")).To(gomega.Equal("p1"))
		gomega.Expect(boxtable.PaneFor(rows, "zzz")).To(gomega.BeEmpty())
		gomega.Expect(boxtable.PaneFor([]boxtable.SessionPane{{SessionID: "a", Pane: "  "}}, "a")).To(
			gomega.BeEmpty(), "a blank pane is no pane")
	})
})

var _ = ginkgo.Describe("the jump URL", func() {
	ginkgo.It("links only an http(s) result, never the /supervisor:jump fallback", func() {
		deps := func(out string) boxtable.JumpDeps {
			return boxtable.JumpDeps{
				PaneFor: func(string) string { return "42" },
				Run:     func(string) (string, int, error) { return out, 0, nil },
			}
		}
		gomega.Expect(boxtable.JumpURL("abc123", deps("https://jump/42\n"))).To(
			gomega.Equal("https://jump/42"))
		gomega.Expect(boxtable.JumpURL("abc123", deps("/supervisor:jump 42\n"))).To(
			gomega.BeEmpty(), "a command is not a URI, so it must not become a hyperlink")
		gomega.Expect(boxtable.JumpURL("abc123", deps(""))).To(gomega.BeEmpty())
	})

	ginkgo.It("resolves nothing when the pane is not a digit id", func() {
		called := false
		deps := boxtable.JumpDeps{
			PaneFor: func(string) string { return "not-a-pane" },
			Run:     func(string) (string, int, error) { called = true; return "", 0, nil },
		}
		gomega.Expect(boxtable.JumpURL("abc123", deps)).To(gomega.BeEmpty())
		gomega.Expect(called).To(gomega.BeFalse(), "a non-digit pane must not be shelled out")
	})

	ginkgo.It("memoises per session prefix", func() {
		calls := 0
		cache := map[string]string{}
		deps := boxtable.JumpDeps{
			PaneFor: func(string) string { return "42" },
			Run: func(string) (string, int, error) {
				calls++
				return "http://j/42", 0, nil
			},
			Cache: cache,
		}
		gomega.Expect(boxtable.JumpURL("abc123", deps)).To(gomega.Equal("http://j/42"))
		gomega.Expect(boxtable.JumpURL("abc123", deps)).To(gomega.Equal("http://j/42"))
		gomega.Expect(calls).To(gomega.Equal(1), "the second call must hit the cache")
	})
})
