// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package deferteardown_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/deferteardown"
)

func TestDeferTeardown(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "defer-teardown helpers")
}

var _ = ginkgo.Describe("the defer helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ResolveTime []struct {
				In  string  `json:"in"`
				Out *string `json:"out"`
				Err *string `json:"err"`
			} `json:"resolve_time"`
			SectionLinks []struct {
				Lines []string `json:"lines"`
				Out   []string `json:"out"`
			} `json:"section_links"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.ResolveTime).NotTo(gomega.BeEmpty())

		now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
		// ⚠️ Assert the spread first — a fixture where every expectation is empty would pass
		// against a port that returns nothing.
		spread := map[string]struct{}{}
		for _, c := range fixture.ResolveTime {
			value, reason := deferteardown.ResolveTime(c.In, now)
			wantValue, wantReason := "", ""
			if c.Out != nil {
				wantValue = *c.Out
			}
			if c.Err != nil {
				wantReason = *c.Err
			}
			spread[wantValue+"|"+wantReason] = struct{}{}
			gomega.Expect(value).To(gomega.Equal(wantValue), "resolve_time(%q)", c.In)
			gomega.Expect(reason).To(gomega.Equal(wantReason), "resolve_time(%q)", c.In)
		}
		gomega.Expect(len(spread)).To(gomega.BeNumerically(">", 1), "the fixture must not be constant")

		for _, c := range fixture.SectionLinks {
			got := deferteardown.SectionLinks(strings.Join(c.Lines, "\n"), "## Tasks")
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "section_links(%v)", c.Lines)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "section_links(%v)", c.Lines)
		}
	})

	ginkgo.It("refuses a time already past rather than rolling to tomorrow", func() {
		now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
		value, reason := deferteardown.ResolveTime("18:00", now)
		gomega.Expect(value).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.ContainSubstring("has already passed"))
		gomega.Expect(reason).To(gomega.ContainSubstring("never rolled to tomorrow silently"))

		value, reason = deferteardown.ResolveTime("19:00", now)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(value).To(gomega.Equal("2026-12-13T19:00:00+00:00"))
	})

	ginkgo.It("keeps a ### subheading inside the section", func() {
		body := "## Tasks\n- [[A]]\n### sub\n- [[D]]\n## Other\n- [[X]]\n"
		gomega.Expect(deferteardown.SectionLinks(body, "## Tasks")).To(gomega.Equal([]string{"A", "D"}))
	})
})
