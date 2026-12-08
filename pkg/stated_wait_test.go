// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ClassifyStatedWait", func() {
	ginkgo.DescribeTable("a session's closing text",
		func(closer string, wantOnOperator bool, wantOk bool) {
			onOperator, ok := ClassifyStatedWait(closer)
			gomega.Expect(ok).To(gomega.Equal(wantOk))
			gomega.Expect(onOperator).To(gomega.Equal(wantOnOperator))
		},
		ginkgo.Entry("blocked on the operator's line", "blocked on your observation line", true, true),
		ginkgo.Entry("a you-run line", "you run: open https://example.test/x", true, true),
		ginkgo.Entry("a pick", "pick — merge #317 as-is or split", true, true),
		ginkgo.Entry("an approve line", "approve: gh pr merge 12", true, true),
		ginkgo.Entry("a wait on a card", "⏰ Ends: the attention card", true, true),
		ginkgo.Entry("a wait on a PR", "⏰ Ends: bborbe/claude-wrapper#311", false, true),
		ginkgo.Entry("a wait on another session", "waiting on the Fleet Manager", false, true),
		ginkgo.Entry("work declared complete", "Readiness 9/10, both gaps closed", false, false),
		ginkgo.Entry("no stated wait", "Readiness audit launched", false, false),
		ginkgo.Entry("an empty closer", "", false, false),
	)
})

var _ = ginkgo.Describe("ClassifyRowState with a stated wait", func() {
	ginkgo.It("reports a stalled row that ended waiting on the operator as waiting-on-operator", func() {
		state, reason := ClassifyRowState(RowStateInput{
			Reason:         reasonProgressStalled,
			StatedWait:     reasonStatedWait,
			WaitOnOperator: true,
		})
		gomega.Expect(state).To(gomega.Equal(RowStateWaitingOnOperator))
		gomega.Expect(reason).To(gomega.Equal(reasonStatedWait))
	})

	ginkgo.It("reports a stalled row that ended waiting on another session as waiting", func() {
		state, reason := ClassifyRowState(RowStateInput{
			Reason:     reasonProgressStalled,
			StatedWait: reasonStatedWait,
		})
		gomega.Expect(state).To(gomega.Equal(RowStateWaiting))
		gomega.Expect(reason).To(gomega.Equal(reasonStatedWait))
	})

	ginkgo.It("still reports a stalled row with no stated wait as broken", func() {
		state, reason := ClassifyRowState(RowStateInput{Reason: reasonProgressStalled})
		gomega.Expect(state).To(gomega.Equal(RowStateBroken))
		gomega.Expect(reason).To(gomega.Equal(reasonProgressStalled))
	})

	ginkgo.It("does not let a stated wait override a live session's verdict", func() {
		state, _ := ClassifyRowState(RowStateInput{
			Reason:         reasonProgressStalled,
			Live:           true,
			StatedWait:     reasonStatedWait,
			WaitOnOperator: true,
		})
		gomega.Expect(state).To(gomega.Equal(RowStateBroken),
			"a live session is judged by its progress, not by an old closer")
	})
})
