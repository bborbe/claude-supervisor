// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("arm ring", func() {
	ginkgo.Describe("ParseArmLines", func() {
		ginkgo.It("reads all three on-disk formats", func() {
			beats := ParseArmLines("1000\n2000 900\n3000 900 tail\nnot-a-number\n")
			gomega.Expect(beats).To(gomega.HaveLen(3))
			gomega.Expect(beats[0].Epoch).To(gomega.Equal(1000.0))
			gomega.Expect(beats[0].Interval).To(gomega.BeNil(), "a single column is LEGACY")
			gomega.Expect(beats[0].Tail).To(gomega.BeFalse())

			gomega.Expect(beats[1].Interval).NotTo(gomega.BeNil())
			gomega.Expect(*beats[1].Interval).To(gomega.Equal(900))

			gomega.Expect(beats[2].Tail).To(gomega.BeTrue(), "the third column is a tail beat")
		})

		ginkgo.It("parses an interval written as a float", func() {
			// The reference is `int(float(parts[1]))`, so `900.0` must read as 900.
			beats := ParseArmLines("1000 900.0\n")
			gomega.Expect(beats).To(gomega.HaveLen(1))
			gomega.Expect(*beats[0].Interval).To(gomega.Equal(900))
		})
	})

	ginkgo.Describe("medianOf", func() {
		ginkgo.It("averages the two middles on an even count", func() {
			// ⚠️ NOT `xs[len/2]`, which is the upper median: PeriodCap is measured
			// against this value, and the upper median gave one subject a cap 2.5x an
			// over-estimate (4478 s against a 3590 s cap, measured 2026-10-20).
			gomega.Expect(medianOf([]float64{1, 2, 3, 4})).To(gomega.Equal(2.5))
		})

		ginkgo.It("takes the middle on an odd count", func() {
			gomega.Expect(medianOf([]float64{1, 2, 3})).To(gomega.Equal(2.0))
		})
	})

	ginkgo.Describe("percentileOf", func() {
		ginkgo.It("interpolates linearly", func() {
			// k = (4-1)*0.9 = 2.7 → xs[2] + (xs[3]-xs[2])*0.7 = 900 + 4100*0.7.
			// Compared with a tolerance: the interpolation lands on 3770.000000000001
			// in float64, and the Python reference drifts the same way.
			gomega.Expect(percentileOf([]float64{900, 900, 900, 5000}, 0.90)).
				To(gomega.BeNumerically("~", 3770.0, 1e-6))
		})
	})
})

var _ = ginkgo.Describe("observed period", func() {
	ginkgo.Describe("periodFloorApplies", func() {
		ginkgo.It("fires on a recorded interval rise", func() {
			short, declared := 900, 3600
			spans := []armSpan{
				{Gap: 900, Interval: &short},
				{Gap: 3600, Interval: &declared},
			}
			gomega.Expect(periodFloorApplies(spans, declared)).To(gomega.BeTrue())
		})

		ginkgo.It("does not fire when a completed gap disproves the rise", func() {
			// The manager declares 3600 but a gap under half of it proves it does not
			// tick at that interval, so the floor would only hide a lapse.
			declared := 3600
			spans := []armSpan{{Gap: 900, Interval: &declared}}
			gomega.Expect(periodFloorApplies(spans, declared)).To(gomega.BeFalse())
		})

		ginkgo.It("fires on a p75 rise when the window carries no intervals at all", func() {
			// A LEGACY window has no recorded interval, so only the gap shape can show
			// the rise — every `.arms` file on this machine was single-column.
			spans := []armSpan{{Gap: 3000}, {Gap: 3600}, {Gap: 3400}}
			gomega.Expect(periodFloorApplies(spans, 3600)).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("ObservedPeriod", func() {
		ginkgo.It("returns false below four head beats", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "goal--a", "1000 900\n1900 900\n2800 900\n")
			_, ok := ObservedPeriod(dir, "goal--a")
			gomega.Expect(ok).To(gomega.BeFalse(),
				"too little history means no observed cadence, never a guess")
		})

		ginkgo.It("measures a steady cadence", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "goal--a", "1000 900\n1900 900\n2800 900\n3700 900\n4600 900\n")
			writeCadence(dir, "goal--a", 900)
			period, ok := ObservedPeriod(dir, "goal--a")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(period).To(gomega.Equal(900.0))
		})

		ginkgo.It("cuts the ring at its last idle gap", func() {
			// ⚠️ A ring straddling an outage measures the IDLE, not the cadence:
			// measured 2026-11-18, a 17 h gap produced period=23997 s and a limit of
			// 24177 s, so a genuinely stopped loop read OK for most of a day.
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "goal--a",
				"1000 900\n1900 900\n2800 900\n3700 900\n12000 900\n12900 900\n13800 900\n14700 900\n")
			writeCadence(dir, "goal--a", 900)
			period, ok := ObservedPeriod(dir, "goal--a")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(period).To(gomega.Equal(900.0),
				"the 8300 s idle gap must not enter the estimate")
		})

		ginkgo.It("caps the p90 at 2.5x the median", func() {
			// One historic stop stays in the retained window for ever without the cap,
			// holding the limit at ~13x the subject's own median.
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "goal--a", "1000 900\n1900 900\n2800 900\n3700 900\n8700 900\n")
			writeCadence(dir, "goal--a", 900)
			period, ok := ObservedPeriod(dir, "goal--a")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(period).To(gomega.Equal(2250.0), "2.5 x the 900 s median")
		})

		ginkgo.It("floors at the declared interval when the manager lengthened it", func() {
			// 900 -> 3600: the old short gaps keep the cap below the interval just
			// declared, so every healthy tick would read STALE until the window rolled.
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "goal--a", "1000 900\n1900 900\n2800 3600\n6400 3600\n")
			writeCadence(dir, "goal--a", 3600)
			period, ok := ObservedPeriod(dir, "goal--a")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(period).To(gomega.Equal(3600.0))
		})

		ginkgo.It("takes the fleet subject's high-water mark over the p90", func() {
			// The fleet round's own duration sits in the tail the p90 discards by
			// construction, so a healthy long round read STALE (1355 s against 1157 s).
			dir := ginkgo.GinkgoT().TempDir()
			writeArms(dir, "fleet--fleet-manager",
				"1000 900\n2355 900\n3710 900\n5065 900\n")
			writeCadence(dir, "fleet--fleet-manager", 900)
			period, ok := ObservedPeriod(dir, "fleet--fleet-manager")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(period).To(gomega.Equal(1355.0),
				"the round's start-to-start gap, not the p90 it is discarded from")
		})
	})
})

// writeArms writes a `<slug>.arms` ring.
func writeArms(dir, slug, content string) {
	gomega.Expect(os.WriteFile(filepath.Join(dir, slug+".arms"),
		[]byte(content), 0o644)).To(gomega.Succeed())
}

// writeCadence writes the declared interval.
func writeCadence(dir, slug string, interval int) {
	gomega.Expect(os.WriteFile(filepath.Join(dir, slug+".cadence"),
		[]byte(fmt.Sprintf("%d\n", interval)), 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("record resolution", func() {
	ginkgo.It("prefers the prefixed record and falls back to the pre-split twin", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "some-goal.arms"),
			[]byte("1000\n"), 0o644)).To(gomega.Succeed())

		path, legacy := ResolveRecord(dir, "goal--some-goal", "arms")
		gomega.Expect(legacy).To(gomega.BeTrue())
		gomega.Expect(strings.HasSuffix(path, "some-goal.arms")).To(gomega.BeTrue())

		gomega.Expect(os.WriteFile(filepath.Join(dir, "goal--some-goal.arms"),
			[]byte("2000\n"), 0o644)).To(gomega.Succeed())
		path, legacy = ResolveRecord(dir, "goal--some-goal", "arms")
		gomega.Expect(legacy).To(gomega.BeFalse())
		gomega.Expect(strings.HasSuffix(path, "goal--some-goal.arms")).To(gomega.BeTrue())
	})
})
