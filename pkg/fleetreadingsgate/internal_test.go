// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the Python-shaped helpers", func() {
	ginkgo.DescribeTable("parseDT accepts the date and timestamp shapes the vault writes",
		func(raw string, want time.Time) {
			got := parseDT(raw)
			gomega.Expect(got).NotTo(gomega.BeNil(), raw)
			gomega.Expect(got.UTC()).To(gomega.Equal(want.UTC()))
		},
		ginkgo.Entry("date only", "2026-12-10", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)),
		ginkgo.Entry("Z suffix", "2026-12-10T12:00:00Z", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
		ginkgo.Entry("offset", "2026-12-10T13:00:00+01:00", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
		ginkgo.Entry("offset-less is UTC", "2026-12-10T21:57:14.244091", time.Date(2026, 12, 10, 21, 57, 14, 244091000, time.UTC)),
		ginkgo.Entry("quoted", `"2026-12-10T12:00:00Z"`, time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
		ginkgo.Entry("minute precision", "2026-12-10T12:00", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
	)

	ginkgo.DescribeTable("parseDT rejects what the Python rejects",
		func(raw string) { gomega.Expect(parseDT(raw)).To(gomega.BeNil(), raw) },
		ginkgo.Entry("empty", ""),
		ginkgo.Entry("garbage", "not-a-date"),
		ginkgo.Entry("bad month", "2026-13-10"),
	)

	ginkgo.It("strips the churn frontmatter block and keeps the rest verbatim", func() {
		fm := "status: in_progress\nmetrics_sessions:\n    - session_id: abc\n      started_at: x\nphase: execution"
		gomega.Expect(stripChurn(fm, churnFMKeys)).To(gomega.Equal("status: in_progress\nphase: execution"))
	})

	ginkgo.It("drops a task defer_date but keeps a goal defer_date", func() {
		fm := "status: in_progress\ndefer_date: 2026-12-20"
		gomega.Expect(stripChurn(fm, taskChurnKeys)).To(gomega.Equal("status: in_progress"))
		gomega.Expect(stripChurn(fm, churnFMKeys)).To(gomega.Equal(fm))
	})

	ginkgo.It("reads one section up to the next heading", func() {
		text := "## Goals\n[[A]]\n[[B]]\n## Other\nx\n"
		gomega.Expect(section(text, "Goals")).To(gomega.Equal("[[A]]\n[[B]]"))
	})

	ginkgo.It("splits frontmatter with the script's anchored regex", func() {
		block := splitFrontmatter("---\nstatus: in_progress\n---\n\nbody\n")
		gomega.Expect(block).NotTo(gomega.BeNil())
		gomega.Expect(*block).To(gomega.Equal("status: in_progress"))
		gomega.Expect(splitFrontmatter("no frontmatter")).To(gomega.BeNil())
	})

	ginkgo.It("hashes terms order-independently and moves on any term", func() {
		gomega.Expect(digestOf([]string{"a", "b"})).To(gomega.Equal(digestOf([]string{"b", "a"})))
		gomega.Expect(digestOf([]string{"a"})).NotTo(gomega.Equal(digestOf([]string{"a", "b"})))
	})

	ginkgo.It("formats timestamps like Python's isoformat", func() {
		utc := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		gomega.Expect(pythonISOFormat(utc)).To(gomega.Equal("2026-12-10T12:00:00+00:00"))
		micro := time.Date(2026, 12, 10, 12, 0, 0, 244091000, time.UTC)
		gomega.Expect(pythonISOFormat(micro)).To(gomega.Equal("2026-12-10T12:00:00.244091+00:00"))
		zone := time.FixedZone("", 3600)
		gomega.Expect(pythonISOFormat(time.Date(2026, 12, 10, 13, 0, 0, 0, zone))).
			To(gomega.Equal("2026-12-10T13:00:00+01:00"))
	})
})
