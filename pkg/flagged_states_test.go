// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("held state", func() {
	ginkgo.DescribeTable("which state holds a row before any liveness check",
		func(row FlaggedRow, wantReason string) {
			gomega.Expect(heldStateReason(row)).To(gomega.Equal(wantReason))
		},
		ginkgo.Entry("an unflagged todo row is the approval inbox", FlaggedRow{
			Name: "unflagged-todo", Phase: "todo",
		}, "awaiting-approval"),
		ginkgo.Entry("an operator-flagged todo row is approved and is not held", FlaggedRow{
			Name: "operator-todo", Phase: "todo", FlagSetBy: "operator",
		}, ""),
		ginkgo.Entry("a legacy-flagged todo row is approved and is not held", FlaggedRow{
			Name: "legacy-todo", Phase: "todo", FlagSetBy: "legacy",
		}, ""),
		ginkgo.Entry("an agent-set todo row still holds — the flag is not an approval", FlaggedRow{
			Name: "agent-todo", Phase: "todo", FlagSetBy: "agent",
		}, "awaiting-approval"),
		ginkgo.Entry("an unrecorded todo row still holds", FlaggedRow{
			Name: "unrecorded-todo", Phase: "todo", FlagSetBy: "unknown",
		}, "awaiting-approval"),
		ginkgo.Entry("an operator-flagged todo row with a future defer holds as deferred", FlaggedRow{
			Name: "operator-todo-deferred", Phase: "todo", FlagSetBy: "operator", Deferred: true,
		}, "deferred"),
		ginkgo.Entry("an unflagged todo row outranks its defer", FlaggedRow{
			Name: "unflagged-todo-deferred", Phase: "todo", Deferred: true,
		}, "awaiting-approval"),
		ginkgo.Entry("a planning row is not held", FlaggedRow{
			Name: "planning", Phase: "planning", FlagSetBy: "operator",
		}, ""),
	)
})
