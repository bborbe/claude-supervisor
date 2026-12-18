// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"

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
		kept := openGateRecords(context.Background(), records, GateContext{})
		gomega.Expect(kept).To(gomega.HaveLen(1))
		gomega.Expect(kept[0].SessionID).To(gomega.Equal("gate"))
	})

	ginkgo.It("drops a closer that restates an open pane", func() {
		records := []FeedRecord{
			{SessionID: "peer-open", Kind: "question", State: "open", Pane: "285", Detail: "Allow?"},
			{SessionID: "peer", Kind: "question", State: "open", Pane: "17", Detail: "see pane 285"},
		}
		kept := openGateRecords(context.Background(), records, GateContext{Panes: openPanes(context.Background(), records, GateContext{})})
		gomega.Expect(kept).To(gomega.HaveLen(1))
		gomega.Expect(kept[0].SessionID).To(gomega.Equal("peer-open"))
	})

	ginkgo.It("keeps a panel when the caller enumerates panels", func() {
		records := []FeedRecord{
			{SessionID: "panel", Kind: "question", State: "open", Event: "Stop", Detail: "pick — 1. ship"},
		}
		gomega.Expect(openGateRecords(context.Background(), records, GateContext{})).To(gomega.BeEmpty())
		gomega.Expect(openGateRecords(context.Background(), records, GateContext{IncludePanels: true})).To(gomega.HaveLen(1))
	})
})

// The card surface now carries the task-status lookup the reference's first pass
// carries, so a reapable close gate's pane no longer suppresses a real peer closer.
var _ = ginkgo.Describe("taskStatusFromCloser", func() {
	ginkgo.It("reads the status of the task the closer names", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "25 Tasks", "Example.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte("---\nstatus: completed\n---\n"), 0o644)).
			To(gomega.Succeed())
		rec := FeedRecord{Detail: "👤 You: approve: /vault-cli:session-close\n" +
			"📌 Task: [Example](obsidian://open?vault=v&file=25%20Tasks%2FExample)"}
		got := taskStatusFromCloser(context.Background(), withDiskSources(Config{Vault: dir}))(rec)
		gomega.Expect(got).To(gomega.Equal("completed"))
	})

	ginkgo.It("returns empty when the page is not on disk", func() {
		rec := FeedRecord{Detail: "📌 Task: [Gone](obsidian://open?vault=v&file=25%20Tasks%2FGone)"}
		got := taskStatusFromCloser(context.Background(), withDiskSources(Config{Vault: ginkgo.GinkgoT().TempDir()}))(rec)
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("returns empty when the closer names no task", func() {
		rec := FeedRecord{Detail: "👤 You: approve: /vault-cli:session-close"}
		got := taskStatusFromCloser(context.Background(), withDiskSources(Config{Vault: ginkgo.GinkgoT().TempDir()}))(rec)
		gomega.Expect(got).To(gomega.BeEmpty())
	})
})
