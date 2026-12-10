// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("log line: one line per run in the frozen format", func() {
	ginkgo.It("matches the frozen shape for the parity census", func() {
		census := parityCensus()
		line := LogLine(census, Stats{Anchored: 10, Subjects: 4}, FleetNote(census))
		gomega.Expect(line).To(gomega.MatchRegexp(
			`^.+ claude-session-census: ok total=36 series=5 .* \| tok 15m manager=[0-9]+ worker=[0-9]+ \| fleet .+$`))
		gomega.Expect(strings.Contains(line, "tok 15m manager=")).To(gomega.BeTrue())
	})

	ginkgo.It("prefixes a partial run and names an unavailable fleet", func() {
		census := Census{
			Now:           time.Unix(1, 0),
			Partial:       true,
			PartialReason: "task index unavailable",
			FleetErr:      "classifier exit 1",
		}
		line := LogLine(census, Stats{}, FleetNote(census))
		gomega.Expect(line).To(gomega.ContainSubstring(
			"| fleet partial: task index unavailable; unavailable: classifier exit 1"))
	})

	ginkgo.It("writes a failure line without a token slot", func() {
		line := FailLine(time.Unix(1, 0), "push failed")
		gomega.Expect(line).To(gomega.ContainSubstring("FAIL "))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("tok"))
	})
})
