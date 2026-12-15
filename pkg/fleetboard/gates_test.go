// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("GateAttribution", func() {
	gates := map[string]bool{"s1": true}

	ginkgo.It("names a single pane and gate kind", func() {
		got := fleetboard.GateAttribution([]fleetboard.GateRecord{
			{SessionID: "s1", Pane: "7", Kind: "permission"},
		}, gates)
		gomega.Expect(got).To(gomega.Equal(map[string]string{"s1": "pane 7 — open permission gate"}))
	})

	ginkgo.It("pluralises multiple panes", func() {
		got := fleetboard.GateAttribution([]fleetboard.GateRecord{
			{SessionID: "s1", Pane: "12", Kind: "permission"},
			{SessionID: "s1", Pane: "3", Kind: "permission"},
		}, gates)
		gomega.Expect(got["s1"]).To(gomega.Equal("panes 3, 12 — open permission gates"))
	})

	ginkgo.It("lists multiple gate kinds", func() {
		got := fleetboard.GateAttribution([]fleetboard.GateRecord{
			{SessionID: "s1", Pane: "7", Kind: "question"},
			{SessionID: "s1", Pane: "7", Kind: "permission"},
		}, gates)
		gomega.Expect(got["s1"]).To(gomega.Equal("pane 7 — open permission, question gates"))
	})

	ginkgo.It("ignores a non-gate kind, an empty pane, and an un-gated session", func() {
		got := fleetboard.GateAttribution([]fleetboard.GateRecord{
			{SessionID: "s1", Pane: "7", Kind: "idle"},
			{SessionID: "s1", Pane: "", Kind: "permission"},
			{SessionID: "s2", Pane: "9", Kind: "permission"},
		}, gates)
		gomega.Expect(got).To(gomega.BeEmpty())
	})
})
