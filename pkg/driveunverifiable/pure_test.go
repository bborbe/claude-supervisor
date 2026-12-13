// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveunverifiable"
)

func TestDriveUnverifiable(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "drive-unverifiable helpers")
}

var _ = ginkgo.Describe("the closer reader", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		type lineCase struct {
			In  string `json:"in"`
			Out bool   `json:"out"`
		}
		var fixture struct {
			IsCloserLine      []lineCase `json:"is_closer_line"`
			IsCondensedCloser []lineCase `json:"is_condensed_closer"`
			LastCloser        []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"last_closer"`
			StripMirror []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"strip_mirror"`
			NudgeText []struct {
				Closer string `json:"closer"`
				Streak int    `json:"streak"`
				Out    string `json:"out"`
			} `json:"nudge_text"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.IsCloserLine).NotTo(gomega.BeEmpty())

		for _, c := range fixture.IsCloserLine {
			gomega.Expect(driveunverifiable.IsCloserLine(c.In)).To(gomega.Equal(c.Out), "is_closer_line(%q)", c.In)
		}
		for _, c := range fixture.IsCondensedCloser {
			gomega.Expect(driveunverifiable.IsCondensedCloser(c.In)).To(gomega.Equal(c.Out), "condensed(%q)", c.In)
		}
		for _, c := range fixture.LastCloser {
			gomega.Expect(driveunverifiable.LastCloser(c.In)).To(gomega.Equal(c.Out), "last_closer(%q)", c.In)
		}
		for _, c := range fixture.StripMirror {
			gomega.Expect(driveunverifiable.StripMirror(c.In)).To(gomega.Equal(c.Out), "strip_mirror(%q)", c.In)
		}
		for _, c := range fixture.NudgeText {
			gomega.Expect(driveunverifiable.NudgeText(c.Closer, c.Streak)).To(gomega.Equal(c.Out), "nudge(%q)", c.Closer)
		}
	})

	ginkgo.It("never treats a bare anchor line as a closer", func() {
		gomega.Expect(driveunverifiable.IsCloserLine("📌 Task: [[Some Task]] — execution")).To(gomega.BeFalse())
		gomega.Expect(driveunverifiable.IsCloserLine("📌 Task: [[Some Task]] · 🟡 WAITING · ⏰ Ends: x")).To(gomega.BeTrue())
	})

	ginkgo.It("strips every mirror pair, not just the first", func() {
		begin, end := driveunverifiable.DigestBegin, driveunverifiable.DigestEnd
		body := "a\n" + begin + "\nstale1\n" + end + "\nb\n" + begin + "\nstale2\n" + end + "\nc\n"
		got := driveunverifiable.StripMirror(body)
		gomega.Expect(got).NotTo(gomega.ContainSubstring("stale1"))
		gomega.Expect(got).NotTo(gomega.ContainSubstring("stale2"))
		gomega.Expect(got).To(gomega.ContainSubstring("a"))
		gomega.Expect(got).To(gomega.ContainSubstring("c"))
	})
})

var _ = ginkgo.Describe("the decision", func() {
	ginkgo.It("advances the streak the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Advance []struct {
				Entry       map[string]any `json:"entry"`
				Prior       map[string]any `json:"prior"`
				LedgerRound string         `json:"ledger_round"`
				RoundTag    string         `json:"round_tag"`
				Out         []any          `json:"out"`
			} `json:"advance"`
			Decide []struct {
				SID   string         `json:"sid"`
				Entry map[string]any `json:"entry"`
				Pane  string         `json:"pane"`
				Text  *string        `json:"text"`
				Out   struct {
					Action   string `json:"action"`
					PaneLine string `json:"pane_line"`
					Closer   string `json:"closer"`
					Why      string `json:"why"`
				} `json:"out"`
			} `json:"decide"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Advance).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.Decide).NotTo(gomega.BeEmpty())

		for _, c := range fixture.Advance {
			streak, round := driveunverifiable.Advance(c.Entry, c.Prior, c.LedgerRound, c.RoundTag)
			gomega.Expect(float64(streak)).To(gomega.Equal(c.Out[0]), "advance(%v)", c.Entry)
			gomega.Expect(round).To(gomega.Equal(c.Out[1]), "advance(%v)", c.Entry)
		}
		for _, c := range fixture.Decide {
			got := driveunverifiable.Decide(c.SID, c.Entry, c.Pane, c.Text, func(p string) string { return "L:" + p })
			gomega.Expect(string(got.Action)).To(gomega.Equal(c.Out.Action), "decide(%s)", c.SID)
			gomega.Expect(got.PaneLine).To(gomega.Equal(c.Out.PaneLine), "decide(%s)", c.SID)
			gomega.Expect(got.Closer).To(gomega.Equal(c.Out.Closer), "decide(%s)", c.SID)
			gomega.Expect(got.Why).To(gomega.Equal(c.Out.Why), "decide(%s)", c.SID)
		}
	})
})
