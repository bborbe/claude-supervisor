// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("openGateRecords", func() {
	ginkgo.It("keeps only the records the predicate accepts", func() {
		records := []FeedRecord{
			{SessionID: "gate", Kind: "permission", State: "open", Detail: "Allow?"},
			{SessionID: "idle", Kind: "idle", State: "open"},
			{SessionID: "panel", Kind: "question", State: "open", Event: "Stop", Detail: "pick — 1. ship"},
		}
		kept := openGateRecords(records, GateContext{})
		gomega.Expect(kept).To(gomega.HaveLen(1))
		gomega.Expect(kept[0].SessionID).To(gomega.Equal("gate"))
	})

	ginkgo.It("drops a closer that restates an open pane", func() {
		records := []FeedRecord{
			{SessionID: "peer-open", Kind: "question", State: "open", Pane: "285", Detail: "Allow?"},
			{SessionID: "peer", Kind: "question", State: "open", Pane: "17", Detail: "see pane 285"},
		}
		kept := openGateRecords(records, GateContext{Panes: openPanes(records, GateContext{})})
		gomega.Expect(kept).To(gomega.HaveLen(1))
		gomega.Expect(kept[0].SessionID).To(gomega.Equal("peer-open"))
	})

	ginkgo.It("keeps a panel when the caller enumerates panels", func() {
		records := []FeedRecord{
			{SessionID: "panel", Kind: "question", State: "open", Event: "Stop", Detail: "pick — 1. ship"},
		}
		gomega.Expect(openGateRecords(records, GateContext{})).To(gomega.BeEmpty())
		gomega.Expect(openGateRecords(records, GateContext{IncludePanels: true})).To(gomega.HaveLen(1))
	})
})
