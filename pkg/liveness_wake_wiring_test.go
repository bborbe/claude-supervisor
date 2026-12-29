// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The state read and the guard are driven together: the read once failed on every call
// and returned "", which the guard takes as "nothing holds this subject".
var _ = ginkgo.Describe("wakeSubjectState", func() {
	ctx := context.Background()
	// An empty composer, which the guard would wake.
	idle := "❯ \n"

	ginkgo.DescribeTable("holds back the wake of a finished subject",
		func(frontmatter, want string) {
			vault := ginkgo.GinkgoT().TempDir()
			writeOpenPage(vault, openTopicTestFolder, "Some Topic", frontmatter)

			state := wakeSubjectState(ctx, "Some Topic", WakeValidBranchesTopic, vault)

			gomega.Expect(PaneGuardVerdictWithReason(&idle, true, state, "")).To(gomega.Equal(want))
		},
		ginkgo.Entry("completed, no running field", "status: completed", VerdictSkipStopped),
		ginkgo.Entry("aborted, no running field", "status: aborted", VerdictSkipStopped),
		ginkgo.Entry("completed, operator flag",
			"status: completed\nflag: true\nflag_set_by: operator", VerdictSkipStopped),
		ginkgo.Entry("stood down", "status: in_progress\nrunning: false", VerdictSkipStopped),
		ginkgo.Entry("in progress", "status: in_progress", VerdictWake),
	)

	ginkgo.DescribeTable("reads the subject's own date gate as asleep only while it is ahead",
		func(frontmatter string, want bool) {
			vault := ginkgo.GinkgoT().TempDir()
			writeOpenPage(vault, openTopicTestFolder, "Some Topic", frontmatter)

			gomega.Expect(WakeSubjectAsleep(ctx, "Some Topic", WakeValidBranchesTopic, vault)).
				To(gomega.Equal(want))
		},
		ginkgo.Entry("future defer_date", "status: in_progress\ndefer_date: 2999-01-01", true),
		ginkgo.Entry("past defer_date", "status: in_progress\ndefer_date: 2020-01-01", false),
		ginkgo.Entry("no defer_date", "status: in_progress", false),
		ginkgo.Entry("finished, future defer_date", "status: completed\ndefer_date: 2999-01-01", false),
	)
})
