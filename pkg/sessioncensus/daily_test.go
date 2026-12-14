// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// parityDailyInput builds the synthetic input that reproduces the captured
// day-end entry. The two parked strings are the exact shapes the instrument's
// ParkedReason produces.
func parityDailyInput() DailyInput {
	return DailyInput{
		Stamp:   "2026-12-10 18:52",
		Carrier: DailyCarrier,
		At:      "23:55",
		PID:     12345,
		Total:   46,
		Statuses: map[string]int{
			"busy":    22,
			"idle":    15,
			"shell":   7,
			"waiting": 1,
		},
		Activity: Activity{
			WindowMin: 15,
			Counts: map[string]int{
				"working":  36,
				"light":    3,
				"watching": 1,
				"idle":     6,
			},
			IdleTotal:                 6,
			IdleExcludingTestSessions: 6,
			RulePrefixes:              []string{"drill-work", "claude-wrapper", "claude-supervisor-"},
			RulePattern:               "^claude-[0-9a-f]{2}$",
		},
		Idle: []IdleSession{
			{SessionID: "00000001", Name: "Placeholder Task One"},
			{SessionID: "00000002", Name: "Placeholder Task Two"},
			{SessionID: "00000003", Name: "Placeholder Task Three"},
			{SessionID: "00000004", Name: "Placeholder Task Four"},
			{
				SessionID: "00000005",
				Name:      "Placeholder Task Five",
				Parked:    "parked: `defer_date 2026-12-17` on Placeholder Goal Five",
			},
			{
				SessionID: "00000006",
				Name:      "Placeholder Task Six",
				Parked: "parked — closer: PARKED 2026-12-10T17:31:56.712Z 👤 You: pick — " +
					"1. Placeholder option one · 2. Placeholder option two · 3. Leave it as is",
			},
		},
	}
}

var _ = ginkgo.Describe("daily-parity: the entry renderer reproduces the captured fixture", func() {
	ctx := context.Background()

	ginkgo.It("renders the captured fixture byte for byte", func() {
		rendered, err := RenderDaily(ctx, parityDailyInput())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fixture, err := os.ReadFile("testdata/daily-entry.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		// The capture is --dry-run stdout, which appends one newline to the
		// entry; the writer adds the same blank separator line to the page.
		got := rendered + "\n"
		equal := got == string(fixture)
		ginkgo.GinkgoWriter.Printf("lines=%d equal=%v\n", strings.Count(rendered, "\n"), equal)
		gomega.Expect(got).To(gomega.Equal(string(fixture)))
	})

	ginkgo.It("renders a different text for a different set", func() {
		base, err := RenderDaily(ctx, parityDailyInput())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		changed := parityDailyInput()
		changed.Idle[0].Parked = "parked: `defer_date 2026-12-17` on Placeholder Goal Zero"
		other, err := RenderDaily(ctx, changed)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(other).NotTo(gomega.Equal(base))
	})

	ginkgo.It("renders the empty lists and an empty activity set as none", func() {
		rendered, err := RenderDaily(ctx, DailyInput{
			Stamp:   "2026-12-10 18:52",
			Carrier: DailyCarrier,
			At:      "23:55",
			PID:     12345,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Count(rendered, "- none")).To(gomega.Equal(2))
		gomega.Expect(rendered).To(gomega.ContainSubstring("no sessions"))
		gomega.Expect(rendered).To(gomega.ContainSubstring("→ `none` of 0"))
		gomega.Expect(strings.HasSuffix(rendered, "\n")).To(gomega.BeTrue())
		gomega.Expect(strings.HasSuffix(rendered, "\n\n")).To(gomega.BeFalse())
	})

	ginkgo.It("renders a short session id without panicking", func() {
		rendered, err := RenderDaily(ctx, DailyInput{
			Stamp:   "2026-12-10 18:52",
			Carrier: DailyCarrier,
			At:      "23:55",
			PID:     12345,
			Idle:    []IdleSession{{SessionID: "abc", Name: "Short"}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rendered).To(gomega.ContainSubstring("`abc`"))
	})

	ginkgo.It("carries no live identifier in the fixture", func() {
		fixture, err := os.ReadFile("testdata/daily-entry.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		text := string(fixture)

		ids := regexp.MustCompile("`[0-9a-f]{8}`").FindAllString(text, -1)
		gomega.Expect(ids).NotTo(gomega.BeEmpty())
		for _, id := range ids {
			gomega.Expect(id).To(gomega.MatchRegexp("^`0000000[0-9]`$"),
				"a live session id survived in the fixture: %s", id)
		}

		names := regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(text, -1)
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, match := range names {
			gomega.Expect(match[1]).To(gomega.HavePrefix("Placeholder "),
				"a live session name survived in the fixture: %s", match[1])
		}

		placeholderLines := 0
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "Placeholder ") {
				placeholderLines++
			}
		}
		gomega.Expect(placeholderLines).To(gomega.Equal(6))
	})
})
