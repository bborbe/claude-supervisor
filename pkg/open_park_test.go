// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// parkStateDir builds a temp sweep-gate dir holding the given marker files.
func parkStateDir(markers map[string]string) string {
	dir := ginkgo.GinkgoT().TempDir()
	for name, content := range markers {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	}
	return dir
}

// There is no `.stopped` park any more: `running` replaced the stop mark, so a
// stopped subject is one whose `running` was cleared. What remains here is the
// sleep marker and the page's `defer_date`.
var _ = ginkgo.Describe("sweepGateParkReader", func() {
	now := time.Date(2026, time.November, 30, 13, 0, 0, 0, time.UTC)
	ctx := context.Background()

	ginkgo.It("reads an unexpired .sleeping marker", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.sleeping": "2026-11-30T18:00:00+01:00",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkSleeping))
		gomega.Expect(park.Marker).To(gomega.Equal("topic--echo-sky-run.sleeping"))
		gomega.Expect(park.Instant).To(gomega.Equal("2026-11-30T18:00:00+01:00"))
	})

	ginkgo.It("does not park an expired .sleeping marker", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.sleeping": "2026-11-30T12:00:00+01:00",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a leftover .stopped marker — the stop mark is no longer read", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: map[string]string{
				"stopped":   "true",
				"stop_date": "2026-11-30T12:08:21+0100",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("reads a future defer_date", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{"defer_date": "2026-12-01"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkDefer))
		gomega.Expect(park.Marker).To(gomega.Equal("defer_date"))
		gomega.Expect(park.Instant).To(gomega.Equal("2026-12-01"))
	})

	ginkgo.It("does not park a past defer_date", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{"defer_date": "2026-11-01"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("reports an unparked subject as the zero OpenPark", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park).To(gomega.Equal(OpenPark{}))
	})

	ginkgo.It("SleepUntil returns nil when the subject carries no .sleeping marker", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateSleepMarkerReader(dir, fixedNow(now))
		until, err := reader.SleepUntil(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(until).To(gomega.BeNil())
	})

	ginkgo.It("SleepUntil returns the .sleeping instant the by-name open reads", func() {
		dir := parkStateDir(map[string]string{
			"goal--some-goal.sleeping": "2026-12-29T00:00:00+01:00",
		})
		reader := NewSweepGateSleepMarkerReader(dir, fixedNow(now))
		until, err := reader.SleepUntil(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(until).NotTo(gomega.BeNil())
		gomega.Expect(until.UTC()).To(gomega.Equal(
			time.Date(2026, 12, 28, 23, 0, 0, 0, time.UTC)))
	})

	ginkgo.It("SleepUntil reads the branch-prefixed file only", func() {
		dir := parkStateDir(map[string]string{
			"task--some-goal.sleeping": "2026-12-29T00:00:00+01:00",
		})
		reader := NewSweepGateSleepMarkerReader(dir, fixedNow(now))
		until, err := reader.SleepUntil(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(until).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("DecideOpen park arms", func() {
	parkedFacts := func(kind, marker, instant string, force bool) OpenRowFacts {
		facts := factsFor(OpenKindTopic, "Echo Sky Run", nil)
		facts.Row.Force = force
		facts.Park = OpenPark{Kind: kind, Marker: marker, Instant: instant}
		return facts
	}

	ginkgo.It("refuses a .sleeping subject", func() {
		decision := DecideOpen(parkedFacts(
			OpenParkSleeping, "topic--echo-sky-run.sleeping", "2026-11-30T18:00:00+01:00", false,
		))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("topic--echo-sky-run.sleeping"))
		gomega.Expect(decision.Verdict.Remedy).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("refuses a future defer_date", func() {
		decision := DecideOpen(parkedFacts(
			OpenParkDefer, "defer_date", "2026-12-01", false,
		))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("defer_date"))
	})

	ginkgo.It("fails closed when the park state could not be read", func() {
		facts := factsFor(OpenKindTopic, "Echo Sky Run", nil)
		facts.ParkErr = os.ErrPermission
		decision := DecideOpen(facts)
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
	})

	ginkgo.It("opens a forced row and records the override", func() {
		decision := DecideOpen(parkedFacts(
			OpenParkSleeping, "topic--echo-sky-run.sleeping", "2026-11-30T18:00:00+01:00", true,
		))
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())
		gomega.Expect(decision.ParkOverride.Marker).To(gomega.Equal("topic--echo-sky-run.sleeping"))
	})

	ginkgo.It("opens an unparked subject unchanged", func() {
		decision := DecideOpen(factsFor(OpenKindTopic, "Echo Sky Run", nil))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchCreate))
		gomega.Expect(decision.ParkOverride).To(gomega.BeNil())
	})
})
