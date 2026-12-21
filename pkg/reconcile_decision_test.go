// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("DecideReconcile", func() {
	ginkgo.DescribeTable("one row's wanted state against its actual state",
		func(facts ReconcileFacts, want ReconcileAction) {
			gomega.Expect(DecideReconcile(facts)).To(gomega.Equal(want))
		},
		ginkgo.Entry("running true and absent opens",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualAbsent},
			ReconcileOpen),
		ginkgo.Entry("running true and live does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive},
			ReconcileNoop),
		ginkgo.Entry("running true and unknown does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualUnknown},
			ReconcileNoop),
		ginkgo.Entry("running false and live closes",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualLive},
			ReconcileClose),
		ginkgo.Entry("running false and absent does nothing",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualAbsent},
			ReconcileNoop),
		ginkgo.Entry("running false and unknown does nothing",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualUnknown},
			ReconcileNoop),
		ginkgo.Entry("no running key does nothing",
			ReconcileFacts{RunningSet: false, Actual: RowActualAbsent},
			ReconcileNoop),
		ginkgo.Entry("no running key with a live session does nothing",
			ReconcileFacts{RunningSet: false, Actual: RowActualLive},
			ReconcileNoop),
		ginkgo.Entry("a held row with a live session closes",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, HoldOrDeferred: true},
			ReconcileClose),
		ginkgo.Entry("a held row with no session does not open",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualAbsent, HoldOrDeferred: true},
			ReconcileNoop),
		ginkgo.Entry("a held row with an unknown state does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualUnknown, HoldOrDeferred: true},
			ReconcileNoop),
	)
})
