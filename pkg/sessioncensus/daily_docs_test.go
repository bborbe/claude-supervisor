// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// dailyDocsPath is the day-end census contract. The test's working directory is
// the package directory.
const dailyDocsPath = "../../docs/session-census-daily.md"

var _ = ginkgo.Describe("daily-docs: the entry contract names its instruments and bounds", func() {
	var page string

	ginkgo.BeforeEach(func() {
		raw, err := os.ReadFile(dailyDocsPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		page = string(raw)
	})

	// Each literal is a claim the page would otherwise be free to drop: a dependency,
	// a bound, a flag, or the fixture hash. Losing one makes the page describe
	// something the daemon does not do.
	ginkgo.DescribeTable("names what the tick actually does",
		func(literal string) {
			gomega.Expect(page).To(gomega.ContainSubstring(literal),
				"docs/session-census-daily.md no longer mentions %q", literal)
		},
		ginkgo.Entry("the activity instrument", "in-process (`pkg/sessionactivity`)"),
		ginkgo.Entry("the closer instrument", "reap-closer.py"),
		ginkgo.Entry("the parity fixture", "pkg/sessioncensus/testdata/daily-entry.md"),
		ginkgo.Entry("the schedule flag", "--session-census-daily-at"),
		ginkgo.Entry("the hand-run flag", "--session-census-daily-once"),
		ginkgo.Entry("the insertion heading", "# Results"),
		ginkgo.Entry("the activity bound", "120 s"),
		ginkgo.Entry("the closer is in-process", "in-process (`pkg/reapcloser`)"),
		ginkgo.Entry("the page-read bound", "45 s"),
		ginkgo.Entry("the compare-and-swap bound", "3 attempts"),
		ginkgo.Entry("the census source", "in-process snapshot"),
		ginkgo.Entry("the carrier pid", "daemon pid"),
		ginkgo.Entry("the fixture hash",
			"d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77"),
		ginkgo.Entry("the sibling page it must not be confused with", "docs/session-census.md"),
		ginkgo.Entry("the retired launchd label", "de.bborbe.claude-session-census-daily"),
	)
})
