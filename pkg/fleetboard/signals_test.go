// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("CollectSignals", func() {
	var in fleetboard.CollectSignalsInput

	ginkgo.BeforeEach(func() {
		in = fleetboard.CollectSignalsInput{
			LiveIDs: map[string]bool{"s1": true, "s2": true, "s3": true},
			Records: []fleetboard.FeedRecord{
				{SessionID: "s1", Pane: "7", Kind: "permission", Detail: "approve: rm"},
				{SessionID: "s2", Kind: "idle", StoreVouched: true},
				{SessionID: "s3", Pane: "9", Kind: "question", Event: "Stop", Detail: "approve: x"},
			},
			Panes:    map[string]bool{"7": true, "8": true, "9": true},
			Tool:     []fleetboard.FeedRecord{{SessionID: "s1", Pane: "7", TS: 900000}},
			WaitIDs:  map[string]bool{},
			StuckMin: 20,
			Now:      time.Unix(1000000, 0),
			TranscriptAge: func(string) (float64, bool) {
				return 10, true
			},
			FromTranscript: func(r fleetboard.FeedRecord) string {
				if r.SessionID == "s2" {
					return "approve: rm -rf build"
				}
				return ""
			},
			PostedCloser: func(string) string { return "" },
			TaskStatus:   func(fleetboard.FeedRecord) string { return "" },
		}
	})

	ginkgo.It("collects gate, panel and stuck signals", func() {
		got := fleetboard.CollectSignals(in)

		gomega.Expect(got.GateIDs).To(gomega.HaveKey("s1"), "a plain permission gate")
		gomega.Expect(got.GateIDs).To(gomega.HaveKey("s2"), "an idle record promoted to a question")
		gomega.Expect(got.GateIDs).NotTo(gomega.HaveKey("s3"), "a rendered panel is not a block")

		gomega.Expect(got.PanelIDs).To(gomega.HaveKey("s3"))
		gomega.Expect(got.PanelIDs).NotTo(gomega.HaveKey("s1"))

		gomega.Expect(got.StuckIDs).To(gomega.HaveKey("s1"))
		gomega.Expect(got.Attribution["s1"]).To(gomega.Equal("pane 7 — open permission gate"))
	})

	ginkgo.It("suppresses a stuck session that declared a wait", func() {
		in.WaitIDs = map[string]bool{"s1": true}
		got := fleetboard.CollectSignals(in)
		gomega.Expect(got.StuckIDs).NotTo(gomega.HaveKey("s1"))
	})

	ginkgo.It("drops a record whose pane is gone", func() {
		in.Panes = map[string]bool{"8": true}
		got := fleetboard.CollectSignals(in)
		gomega.Expect(got.GateIDs).NotTo(gomega.HaveKey("s1"))
		gomega.Expect(got.StuckIDs).NotTo(gomega.HaveKey("s1"))
	})
})
