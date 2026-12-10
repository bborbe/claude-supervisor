// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the Python text shapes", func() {
	ginkgo.DescribeTable("pyFloat matches repr(float)",
		func(value float64, want string) { gomega.Expect(pyFloat(value)).To(gomega.Equal(want)) },
		ginkgo.Entry("integral", 1760000000.0, "1760000000.0"),
		ginkgo.Entry("fraction", 1760000000.25, "1760000000.25"),
		ginkgo.Entry("zero", 0.0, "0.0"),
		ginkgo.Entry("small", 0.00001, "1e-05"),
		ginkgo.Entry("large", 1e16, "1e+16"),
		ginkgo.Entry("just below the exponent switch", 1e15, "1000000000000000.0"),
	)

	ginkgo.DescribeTable("pyRepr matches repr(str)",
		func(value, want string) { gomega.Expect(pyRepr(value)).To(gomega.Equal(want)) },
		ginkgo.Entry("plain", "abc", `'abc'`),
		ginkgo.Entry("single quote switches the delimiter", "it's", `"it's"`),
		ginkgo.Entry("both quotes keep single and escape it", `it's "x"`, `'it\'s "x"'`),
		ginkgo.Entry("backslash and newline", "a\\b\n", `'a\\b\n'`),
		ginkgo.Entry("non-ascii printable stays", "café", `'café'`),
	)

	ginkgo.It("pyJSONString escapes non-ASCII like ensure_ascii, with surrogate pairs", func() {
		want := "\"" + "\\u00e9" + "\\u2603" + "\\ud83d\\ude00" + "\\\"" + "\\\\" + "\\n" + "\""
		gomega.Expect(pyJSONString("\u00e9\u2603\U0001F600\"\\\n")).To(gomega.Equal(want))
	})

	ginkgo.It("iso floors the epoch to the UTC second", func() {
		gomega.Expect(iso(1760000000.9)).To(gomega.Equal("2025-10-09T08:53:20Z"))
	})
})

var _ = ginkgo.Describe("parseISO", func() {
	ginkgo.DescribeTable("accepts what datetime.fromisoformat accepts",
		func(text string, unix int64) {
			instant, problem := parseISO(text)
			gomega.Expect(problem).To(gomega.BeEmpty())
			gomega.Expect(instant.Unix()).To(gomega.Equal(unix))
		},
		ginkgo.Entry("offset", "2026-12-24T18:00:00+01:00", int64(1798131600)),
		ginkgo.Entry("compact offset", "2026-12-24T18:00:00+0100", int64(1798131600)),
		ginkgo.Entry("short offset", "2026-12-24T18:00:00+01", int64(1798131600)),
		ginkgo.Entry("space separator", "2026-12-24 17:00:00+00:00", int64(1798131600)),
		ginkgo.Entry("fraction truncated to micros", "2026-12-24T17:00:00.1234567+00:00", int64(1798131600)),
		ginkgo.Entry("hour 24 rolls the day", "2026-12-23T24:00:00+00:00", int64(1798070400)),
	)

	ginkgo.DescribeTable("rejects what it rejects",
		func(text string) {
			_, problem := parseISO(text)
			gomega.Expect(problem).ToNot(gomega.BeEmpty())
		},
		ginkgo.Entry("words", "next tuesday"),
		ginkgo.Entry("lowercase z", "2026-12-24T18:00:00z"),
		ginkgo.Entry("month 13", "2026-13-01"),
		ginkgo.Entry("feb 30", "2026-02-30"),
		ginkgo.Entry("hour 25", "2026-12-24T25:00:00"),
	)

	ginkgo.It("reads a naive value as local wall-clock time", func() {
		zone, err := time.LoadLocation("Europe/Berlin")
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		previous := time.Local
		time.Local = zone
		ginkgo.DeferCleanup(func() { time.Local = previous })
		instant, problem := parseISO("2026-12-24T18:00:00")
		gomega.Expect(problem).To(gomega.BeEmpty())
		gomega.Expect(instant.Unix()).To(gomega.Equal(int64(1798131600)))
	})
})
