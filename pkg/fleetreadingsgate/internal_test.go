// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"os"
	"path/filepath"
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
		ginkgo.Entry("feb 30", "2026-02-30"),
		ginkgo.Entry("feb 29 non-leap", "2026-02-29"),
		ginkgo.Entry("hour 25", "2026-12-10T25:00:00Z"),
		ginkgo.Entry("minute 60", "2026-12-10T12:60:00Z"),
		ginkgo.Entry("second 60", "2026-12-10T12:00:60Z"),
		ginkgo.Entry("offset hour 25", "2026-12-10T12:00:00+25:00"),
		ginkgo.Entry("offset minute 60", "2026-12-10T12:00:00+01:60"),
		ginkgo.Entry("year zero", "0000-12-10"),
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

	ginkgo.It("renders pythonStr values like Python's str()", func() {
		gomega.Expect(pythonStr(nil)).To(gomega.Equal("None"))
		gomega.Expect(pythonStr(true)).To(gomega.Equal("True"))
		gomega.Expect(pythonStr("x")).To(gomega.Equal("x"))
		gomega.Expect(pythonStr(6.0)).To(gomega.Equal("6.0"))
		gomega.Expect(pythonStr(6.5)).To(gomega.Equal("6.5"))
	})

	ginkgo.It("pythonMakedirs matches os.makedirs errors and modes", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(pythonMakedirs(filepath.Join(root, "a", "b"))).To(gomega.Succeed())
		file := filepath.Join(root, "file")
		gomega.Expect(os.WriteFile(file, []byte("x"), 0o600)).To(gomega.Succeed())
		err := pythonMakedirs(file)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(pythonErrorName(err)).To(gomega.ContainSubstring("FileExistsError"))
		err = pythonMakedirs(filepath.Join(file, "child"))
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(pythonErrorName(err)).To(gomega.ContainSubstring("NotADirectoryError"))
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

	ginkgo.It("readText matches Python text mode: universal newlines and UTF-8 replacement", func() {
		dir := ginkgo.GinkgoT().TempDir()
		crlf := filepath.Join(dir, "crlf")
		gomega.Expect(os.WriteFile(crlf, []byte("a\r\nb\rc\n"), 0o600)).To(gomega.Succeed())
		text, err := readText(crlf)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.Equal("a\nb\nc\n"))
		bad := filepath.Join(dir, "bad")
		gomega.Expect(os.WriteFile(bad, []byte{0xff, 0xff, 0xe2, 0x82}, 0o600)).To(gomega.Succeed())
		text, err = readText(bad)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.Equal("\uFFFD\uFFFD\uFFFD"))
	})
})
