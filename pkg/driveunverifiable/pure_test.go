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
