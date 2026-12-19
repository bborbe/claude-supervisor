// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ManagerDeclineVerdict", func() {
	valid := func() map[string]any {
		return map[string]any{
			"item_id":     "i1",
			"dedup_key":   "command-approval:abc",
			"target":      "goal:foo",
			"producer_id": "p1",
			"decision":    "deny",
			"resolved_by": "mgr1",
		}
	}

	ginkgo.It("accepts a fully bound manager decline", func() {
		declined, refusal := attentionaskpost.ManagerDeclineVerdict(valid(), "p1", "command-approval:abc")
		gomega.Expect(declined).To(gomega.BeTrue())
		gomega.Expect(refusal).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("fails closed on every other shape",
		func(mutate func(map[string]any)) {
			card := valid()
			mutate(card)
			declined, refusal := attentionaskpost.ManagerDeclineVerdict(card, "p1", "command-approval:abc")
			gomega.Expect(declined).To(gomega.BeFalse())
			gomega.Expect(refusal).NotTo(gomega.BeEmpty())
		},
		ginkgo.Entry("no item id", func(c map[string]any) { delete(c, "item_id") }),
		ginkgo.Entry("not approve-class", func(c map[string]any) { c["dedup_key"] = "other" }),
		ginkgo.Entry("not manager-tier", func(c map[string]any) { c["target"] = "session:abc" }),
		ginkgo.Entry("another producer", func(c map[string]any) { c["producer_id"] = "p2" }),
		ginkgo.Entry("different question", func(c map[string]any) { c["dedup_key"] = "command-approval:zzz" }),
		ginkgo.Entry("decided allow", func(c map[string]any) { c["decision"] = "allow" }),
		ginkgo.Entry("no answer recorded", func(c map[string]any) { delete(c, "decision") }),
		ginkgo.Entry("releasing answer", func(c map[string]any) {
			delete(c, "decision")
			c["answer"] = map[string]any{"kind": "option", "value": "run it"}
		}),
		ginkgo.Entry("no resolved_by", func(c map[string]any) { delete(c, "resolved_by") }),
	)

	ginkgo.It("refuses a nil card", func() {
		declined, _ := attentionaskpost.ManagerDeclineVerdict(nil, "p1", "k")
		gomega.Expect(declined).To(gomega.BeFalse())
	})

	ginkgo.It("refuses when the post names no producer", func() {
		declined, _ := attentionaskpost.ManagerDeclineVerdict(valid(), "", "command-approval:abc")
		gomega.Expect(declined).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("IsManagerSession / IsWorkerPoster", func() {
	ginkgo.It("is false for an empty producer id", func() {
		gomega.Expect(attentionaskpost.IsManagerSession("")).To(gomega.BeFalse())
		gomega.Expect(attentionaskpost.IsWorkerPoster("")).To(gomega.BeFalse())
	})

	ginkgo.It("is false when no registry entry matches", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("CLAUDE_SESSIONS_DIR", dir)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_SESSIONS_DIR") }()
		gomega.Expect(attentionaskpost.IsManagerSession("nobody")).To(gomega.BeFalse())
		gomega.Expect(attentionaskpost.IsWorkerPoster("nobody")).To(gomega.BeFalse())
	})
})
