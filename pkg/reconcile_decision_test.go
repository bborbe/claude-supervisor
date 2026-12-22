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
		ginkgo.Entry("running true, live headless, page wants interactive switches",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: SpawnModeInteractive, ActualMode: RowModeHeadless},
			ReconcileSwitch),
		ginkgo.Entry("running true, live interactive, page wants headless switches",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: SpawnModeHeadless, ActualMode: RowModeInteractive},
			ReconcileSwitch),
		ginkgo.Entry("running true, live and the wanted mode matches does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: SpawnModeHeadless, ActualMode: RowModeHeadless},
			ReconcileNoop),
		ginkgo.Entry("running true, live and the wanted mode is empty does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: "", ActualMode: RowModeInteractive},
			ReconcileNoop),
		ginkgo.Entry("running true, live and the actual mode is unknown does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: SpawnModeInteractive, ActualMode: RowModeUnknown},
			ReconcileNoop),
		ginkgo.Entry("running true, live and the page mode is not a known mode does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, Mode: "other", ActualMode: RowModeHeadless},
			ReconcileNoop),
		ginkgo.Entry("running false, live and a differing wanted mode closes rather than switches",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualLive, Mode: SpawnModeInteractive, ActualMode: RowModeHeadless},
			ReconcileClose),
		ginkgo.Entry("a held row with a differing wanted mode closes rather than switches",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, HoldOrDeferred: true, Mode: SpawnModeInteractive, ActualMode: RowModeHeadless},
			ReconcileClose),
		ginkgo.Entry("no running key with a differing wanted mode does nothing",
			ReconcileFacts{RunningSet: false, Actual: RowActualLive, Mode: SpawnModeInteractive, ActualMode: RowModeHeadless},
			ReconcileNoop),
		ginkgo.Entry("running true, absent and a wanted mode opens rather than switches",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualAbsent, Mode: SpawnModeInteractive, ActualMode: RowModeHeadless},
			ReconcileOpen),
	)
})
