// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("NormalizeCloser", func() {
	ginkgo.It("strips entities and collapses whitespace", func() {
		gomega.Expect(fleetboard.NormalizeCloser("👤 You: &nbsp;&nbsp;&nbsp;nothing")).
			To(gomega.Equal("👤 You: nothing"))
	})
})

var _ = ginkgo.Describe("IsParkedVerb", func() {
	ginkgo.It("detects a parked wait and nothing else", func() {
		gomega.Expect(fleetboard.IsParkedVerb("later (on CI green): merge it")).To(gomega.BeTrue())
		gomega.Expect(fleetboard.IsParkedVerb("nothing")).To(gomega.BeFalse())
		gomega.Expect(fleetboard.IsParkedVerb("")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("IsCloseGateCloser", func() {
	ginkgo.It("accepts the approve form", func() {
		gomega.Expect(fleetboard.IsCloseGateCloser("approve: /vault-cli:session-close")).To(gomega.BeTrue())
	})

	ginkgo.It("accepts a pick whose first disposition closes the session", func() {
		gomega.Expect(fleetboard.IsCloseGateCloser(
			"pick — 1. /vault-cli:session-close (recommended) · 2. keep it open")).To(gomega.BeTrue())
	})

	ginkgo.It("rejects a pick offering other work", func() {
		gomega.Expect(fleetboard.IsCloseGateCloser(
			"pick — 1. keep SC3 as designed · 2. stop")).To(gomega.BeFalse())
	})

	ginkgo.It("rejects a parked wait that mentions closing", func() {
		gomega.Expect(fleetboard.IsCloseGateCloser(
			"later (on CI green): approve: /vault-cli:session-close")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("IsOpenGate", func() {
	gate := fleetboard.FeedRecord{SessionID: "s1", Kind: "permission", Detail: "approve: rm"}

	ginkgo.It("reports an ordinary unanswered gate", func() {
		gomega.Expect(fleetboard.IsOpenGate(gate, fleetboard.GateContext{})).To(gomega.BeTrue())
	})

	ginkgo.It("excludes an answered record, a non-gate kind and a parked wait", func() {
		answered := gate
		answered.State = "answered"
		gomega.Expect(fleetboard.IsOpenGate(answered, fleetboard.GateContext{})).To(gomega.BeFalse())

		idle := gate
		idle.Kind = "idle"
		gomega.Expect(fleetboard.IsOpenGate(idle, fleetboard.GateContext{})).To(gomega.BeFalse())

		parked := gate
		parked.Detail = "later (on CI green): merge"
		gomega.Expect(fleetboard.IsOpenGate(parked, fleetboard.GateContext{})).To(gomega.BeFalse())
	})

	ginkgo.It("excludes a rendered panel unless panels are included", func() {
		panel := fleetboard.FeedRecord{SessionID: "s1", Kind: "question", Event: "Stop", Detail: "approve: x"}
		gomega.Expect(fleetboard.IsOpenGate(panel, fleetboard.GateContext{})).To(gomega.BeFalse())
		gomega.Expect(fleetboard.IsOpenGate(panel, fleetboard.GateContext{IncludePanels: true})).To(gomega.BeTrue())
	})

	ginkgo.It("excludes a close gate whose task is completed", func() {
		closeGate := fleetboard.FeedRecord{
			SessionID: "s1", Kind: "question",
			Detail: "approve: /vault-cli:session-close",
		}
		completed := func(fleetboard.FeedRecord) string { return "completed" }
		gomega.Expect(fleetboard.IsOpenGate(closeGate, fleetboard.GateContext{TaskStatus: completed})).
			To(gomega.BeFalse())
	})

	ginkgo.It("excludes a closer that restates another open pane's gate", func() {
		peer := fleetboard.FeedRecord{SessionID: "s1", Pane: "3", Kind: "question",
			Detail: "the approval in pane 285 is yours"}
		gomega.Expect(fleetboard.IsOpenGate(peer, fleetboard.GateContext{
			OpenPanes: map[string]bool{"285": true},
		})).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("RenderedPanels", func() {
	panel := func(sid string, ts float64) fleetboard.FeedRecord {
		return fleetboard.FeedRecord{SessionID: sid, Kind: "question", Event: "Stop", TS: ts,
			Detail: "approve: x"}
	}

	ginkgo.It("lists panels oldest first and drops a superseded one", func() {
		records := []fleetboard.FeedRecord{
			panel("s2", 20),
			panel("s1", 10),
			panel("s3", 30),
		}
		got := fleetboard.RenderedPanels(records, fleetboard.GateContext{}, map[string]bool{"s3": true}, nil)

		gomega.Expect(got).To(gomega.HaveLen(2))
		gomega.Expect(got[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(got[1].SessionID).To(gomega.Equal("s2"))
	})
})
