// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"context"
	"math"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("BuildRows", func() {
	var (
		ctx context.Context
		now time.Time
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	})

	ginkgo.It("emits one row per registry entry, sorted by bucket then label", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{
				"s1": {Name: "Worker One", Status: "busy"},
				"s2": {Name: "Worker Two", Status: "idle"},
			},
			StuckIDs: map[string]bool{"s2": true},
			Now:      now,
		}

		rows, _ := fleetboard.BuildRows(ctx, in)

		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s2"), "problem bucket leads")
		gomega.Expect(rows[1].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(rows[1].Bucket).To(gomega.Equal(fleetboard.BucketRunning))
		gomega.Expect(rows[1].Cells).To(gomega.HaveLen(5))
		gomega.Expect(rows[1].Cells[1]).To(gomega.Equal("🔄 running"))
	})

	ginkgo.It("strips the registry glyph and falls back to an em dash", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{
				"s1": {Name: "⚙ Worker One", Status: "busy"},
				"s2": {Name: "", Status: "idle"},
			},
			Now: now,
		}

		rows, _ := fleetboard.BuildRows(ctx, in)

		byID := map[string]fleetboard.Row{}
		for _, r := range rows {
			byID[r.SessionID] = r
		}
		gomega.Expect(byID["s1"].Label).To(gomega.Equal("Worker One"))
		gomega.Expect(byID["s2"].Label).To(gomega.Equal("—"))
	})

	ginkgo.It("renders an absent or infinite age as an em dash", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{
				"nil":    {Name: "Nil", Status: "idle"},
				"inf":    {Name: "Inf", Status: "idle"},
				"recent": {Name: "Recent", Status: "idle"},
			},
			Ages: map[string]*float64{
				"inf":    age(math.Inf(1)),
				"recent": age(12),
			},
			HumanAge: func(s float64) string { return "12s ago" },
			Now:      now,
		}

		rows, _ := fleetboard.BuildRows(ctx, in)
		byID := map[string]fleetboard.Row{}
		for _, r := range rows {
			byID[r.SessionID] = r
		}
		gomega.Expect(byID["nil"].Cells[4]).To(gomega.Equal("—"))
		gomega.Expect(byID["inf"].Cells[4]).To(gomega.Equal("—"))
		gomega.Expect(byID["recent"].Cells[4]).To(gomega.Equal("12s ago"))
	})

	ginkgo.It("reports a needs-input row's pane attribution, or the no-pane sentence", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{
				"gated":  {Name: "Gated", Status: "idle"},
				"orphan": {Name: "Orphan", Status: "idle"},
			},
			GateIDs:         map[string]bool{"gated": true, "orphan": true},
			GateAttribution: map[string]string{"gated": "pane 7 — open permission gate"},
			Now:             now,
		}

		_, details := fleetboard.BuildRows(ctx, in)

		gomega.Expect(details["gated"]).To(gomega.Equal("pane 7 — open permission gate"))
		gomega.Expect(details["orphan"]).To(gomega.ContainSubstring("carries no pane id in the attention store"))
	})

	ginkgo.It("reports an operator-keystroke row's closer, or the unreadable sentence", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{
				"k1": {Name: "K1", Status: "idle"},
				"k2": {Name: "K2", Status: "idle"},
			},
			PanelIDs: map[string]bool{"k1": true, "k2": true},
			CloserFromTranscript: func(sid string) string {
				if sid == "k1" {
					return "awaiting your go"
				}
				return ""
			},
			Now: now,
		}

		_, details := fleetboard.BuildRows(ctx, in)

		gomega.Expect(details["k1"]).To(gomega.Equal("waiting on your keystroke: awaiting your go"))
		gomega.Expect(details["k2"]).To(gomega.ContainSubstring("closer not readable from the transcript"))
	})

	ginkgo.It("reports an invalid defer_date", func() {
		in := fleetboard.BuildRowsInput{
			Registry: fleetboard.Registry{"s1": {Name: "S1", Status: "idle"}},
			TaskMeta: map[string]*fleetboard.TaskMeta{
				"s1": {Status: "in_progress", Phase: "execution", OpenBoxes: 1, DeferDate: "not-a-date"},
			},
			Now: now,
		}

		_, details := fleetboard.BuildRows(ctx, in)

		gomega.Expect(details["s1"]).To(gomega.ContainSubstring("defer_date invalid:"))
	})
})
