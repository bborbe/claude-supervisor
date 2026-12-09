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

var _ = ginkgo.Describe("sweepGateParkReader", func() {
	now := time.Date(2026, time.November, 30, 13, 0, 0, 0, time.UTC)
	ctx := context.Background()

	ginkgo.It("reads a .stopped marker and carries its instant verbatim", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("topic--echo-sky-run.stopped"))
		gomega.Expect(park.Instant).To(gomega.Equal("2026-11-30T12:08:21+0100"))
	})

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

	// SC2: the marker file and the page's `stopped` field are ONE rule. Before
	// this, the marker ignored flag recency and the page field was ignored
	// outright, so the open endpoint could refuse `parked` a row the tick
	// reported `open` — and could open a row the tick held.
	ginkgo.It("reopens a task whose flag is newer than its marker", func() {
		dir := parkStateDir(map[string]string{
			"task--some-task.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("still parks a goal whose page flag is newer than its marker", func() {
		// The tick's row source reads `flag_set_at` from a TASK page only, so a goal
		// row carries none. Reopening here on the page's value would disagree with
		// the tick, which fails closed — so the open endpoint fails closed too.
		dir := parkStateDir(map[string]string{
			"goal--some-goal.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
	})

	ginkgo.It("parks a page whose running is false, with no marker file", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{
				"running": "false",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("running"))
	})

	ginkgo.It("parks a page whose running is false even when a flag is newer", func() {
		// `running` is a boolean, so it carries no instant the flag-recency rule could
		// order it by. The operator's explicit stand-down wins; the tick reopens the row
		// when a flag sets `running` again.
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{
				"running":     "false",
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
	})

	ginkgo.It("does not park a page that carries no running field", func() {
		// An ABSENT `running` is not a stand-down: the cutover writes the field, so a
		// page that predates it must keep running.
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("does not park a page whose running is true", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{"running": "true"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	// ⚠️ CUTOVER-DELETABLE: a WORKER's bare stop writes `stopped: true` + `stop_date`
	// on the task page and NO state file, so the legacy page read must stay until the
	// cutover. Dropping it lets the by-name open resume a task the tick still holds.
	ginkgo.It("parks a page stopped field that carries no marker file", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{
				"stopped":   "true",
				"stop_date": "2026-11-30T11:00:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("stopped"))
	})

	ginkgo.It("does not park a task page stopped field the flag outranks", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{
				"stopped":     "true",
				"stop_date":   "2026-11-30T11:00:00+01:00",
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("parks a page stopped field with no readable stop_date (fail-closed)", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{"stopped": "true"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("stopped"))
	})

	ginkgo.It("merges a stale marker with a newer page stop_date", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: map[string]string{
				"stopped":     "true",
				"stop_date":   "2026-11-30T12:45:00+01:00",
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("stopped"))
	})

	ginkgo.It("parks a page whose running is false even when the marker is unreadable", func() {
		// `running` is checked first, so a fail-closed marker cannot override the
		// page's explicit stand-down.
		dir := parkStateDir(map[string]string{
			"goal--some-goal.stopped": "not-an-instant",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindGoal, Name: "Some Goal"},
			OpenPage{Found: true, Fields: map[string]string{"running": "false"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("running"))
	})

	ginkgo.It("prefers running over the legacy page stopped field", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTask, Name: "Some Task"},
			OpenPage{Found: true, Fields: map[string]string{
				"running":     "false",
				"stopped":     "true",
				"stop_date":   "2026-11-30T11:00:00+01:00",
				"flag_set_at": "2026-11-30T12:30:00+01:00",
			}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("running"))
	})

	ginkgo.It("parks an unparseable .stopped marker (fail-closed)", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "not-an-instant",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("topic--echo-sky-run.stopped"))
	})

	ginkgo.It("keeps the marker fallback when the page carries no running", func() {
		// ⚠️ CUTOVER-DELETABLE: this asserts the dual read. Until the writers stop and
		// the cutover deletes the files, a `.stopped` marker still holds the subject even
		// though the page says nothing.
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: map[string]string{}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("topic--echo-sky-run.stopped"))
	})

	ginkgo.It("parks a page whose running is false even when a stale marker exists", func() {
		dir := parkStateDir(map[string]string{
			"topic--echo-sky-run.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateParkReader(dir, fixedNow(now))
		park, err := reader.Park(ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: map[string]string{"running": "false"}},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(park.Kind).To(gomega.Equal(OpenParkStopped))
		gomega.Expect(park.Marker).To(gomega.Equal("running"))
	})

	ginkgo.It("SleepUntil returns nil when the subject carries no .sleeping marker", func() {
		dir := parkStateDir(nil)
		reader := NewSweepGateStopMarkerReader(dir, fixedNow(now))
		until, err := reader.SleepUntil(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(until).To(gomega.BeNil())
	})

	ginkgo.It("SleepUntil returns the .sleeping instant the by-name open reads", func() {
		dir := parkStateDir(map[string]string{
			"goal--some-goal.sleeping": "2026-12-29T00:00:00+01:00",
		})
		reader := NewSweepGateStopMarkerReader(dir, fixedNow(now))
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
		reader := NewSweepGateStopMarkerReader(dir, fixedNow(now))
		until, err := reader.SleepUntil(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(until).To(gomega.BeNil())
	})

	ginkgo.It("StopInstant errors on an unparseable marker, so the tick fails closed", func() {
		dir := parkStateDir(map[string]string{
			"goal--some-goal.stopped": "not-an-instant",
		})
		reader := NewSweepGateStopMarkerReader(dir, fixedNow(now))
		stop, err := reader.StopInstant(ctx, "goal", "Some Goal")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stop).To(gomega.BeNil())
	})

	ginkgo.It("StopInstant returns the marker instant the tick reads", func() {
		dir := parkStateDir(map[string]string{
			"goal--some-goal.stopped": "2026-11-30T12:08:21+0100",
		})
		reader := NewSweepGateStopMarkerReader(dir, fixedNow(now))
		stop, err := reader.StopInstant(ctx, "goal", "Some Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(stop).NotTo(gomega.BeNil())
		gomega.Expect(stop.UTC()).To(gomega.Equal(
			time.Date(2026, 11, 30, 11, 8, 21, 0, time.UTC)))
	})
})

var _ = ginkgo.Describe("DecideOpen park arms", func() {
	parkedFacts := func(kind, marker, instant string, force bool) OpenRowFacts {
		facts := factsFor(OpenKindTopic, "Echo Sky Run", nil)
		facts.Row.Force = force
		facts.Park = OpenPark{Kind: kind, Marker: marker, Instant: instant}
		return facts
	}

	ginkgo.It("refuses a .stopped subject and names the marker and its instant", func() {
		decision := DecideOpen(parkedFacts(
			OpenParkStopped, "topic--echo-sky-run.stopped", "2026-11-30T12:08:21+0100", false,
		))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("topic--echo-sky-run.stopped"))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("2026-11-30T12:08:21+0100"))
		gomega.Expect(decision.Verdict.Remedy).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("refuses a .sleeping subject", func() {
		decision := DecideOpen(parkedFacts(
			OpenParkSleeping, "topic--echo-sky-run.sleeping", "2026-11-30T18:00:00+01:00", false,
		))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("topic--echo-sky-run.sleeping"))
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
			OpenParkStopped, "topic--echo-sky-run.stopped", "2026-11-30T12:08:21+0100", true,
		))
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())
		gomega.Expect(decision.ParkOverride.Marker).To(gomega.Equal("topic--echo-sky-run.stopped"))
	})

	ginkgo.It("opens an unparked subject unchanged", func() {
		decision := DecideOpen(factsFor(OpenKindTopic, "Echo Sky Run", nil))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchCreate))
		gomega.Expect(decision.ParkOverride).To(gomega.BeNil())
	})
})
