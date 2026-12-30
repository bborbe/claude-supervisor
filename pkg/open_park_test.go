// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

	// commands/defer.md step 8: a marker naming the fallback instant outlives the
	// `defer_date` an event wake moves, so a --wake-on task must carry none.
	ginkgo.It("keeps a task parked on a live marker after an event wake, but not on an expired one", func() {
		row := OpenRow{Kind: OpenKindTask, Name: "Parked Task"}
		page := OpenPage{Found: true, Fields: map[string]string{"defer_date": now.Format(time.RFC3339)}}
		parkWith := func(until time.Time) OpenPark {
			dir := parkStateDir(map[string]string{"task--parked-task.sleeping": until.Format(time.RFC3339) + "\n"})
			park, err := NewSweepGateParkReader(dir, fixedNow(now)).Park(ctx, row, page)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			return park
		}
		gomega.Expect(parkWith(now.Add(8 * time.Hour)).Kind).To(gomega.Equal(OpenParkSleeping))
		gomega.Expect(parkWith(now).Kind).To(gomega.BeEmpty())
	})

	ginkgo.It("has defer.md write no live sleep for a --wake-on task", func() {
		_, rest, found := strings.Cut(readRepoFile("../commands/defer.md"), "\n8. **Record the sleep")
		gomega.Expect(found).To(gomega.BeTrue())
		step, _, found := strings.Cut(rest, "\n9. ")
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(step).To(gomega.ContainSubstring("with `--wake-on` gets no sleep"))
		gomega.Expect(step).To(gomega.ContainSubstring("--until \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\""))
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

	ginkgo.It("opens a forced row for the operator session and records the override", func() {
		facts := parkedFacts(
			OpenParkStopped, "topic--echo-sky-run.stopped", "2026-11-30T12:08:21+0100", true,
		)
		facts.CallerRole = RoleHuman
		facts.CallerLive = true
		decision := DecideOpen(facts)
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())
		gomega.Expect(decision.ParkOverride.Marker).To(gomega.Equal("topic--echo-sky-run.stopped"))
	})

	// SC2: an agent's force is refused and the refusal names the card route,
	// never force.
	ginkgo.It("refuses an agent's forced open and names the card route", func() {
		facts := parkedFacts(
			OpenParkStopped, "topic--echo-sky-run.stopped", "2026-11-30T12:08:21+0100", true,
		)
		facts.CallerRole = RoleAgent
		decision := DecideOpen(facts)
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("attention-ask post"))
		gomega.Expect(decision.Verdict.Message).NotTo(gomega.ContainSubstring("force: true"))
		gomega.Expect(decision.ParkOverride).To(gomega.BeNil())
	})

	// SC2: the operator flag that keeps the row running, or an operator-answered
	// card for this exact row, authorizes the force.
	ginkgo.It("allows a forced open with the operator flag or an operator card", func() {
		flagged := factsFor(OpenKindTopic, "Echo Sky Run", map[string]string{
			"flag": "true", "flag_set_by": "operator", "status": "in_progress",
		})
		flagged.Row.Force = true
		flagged.Park = OpenPark{Kind: OpenParkDefer, Marker: "defer_date", Instant: "2027-01-01"}
		decision := DecideOpen(flagged)
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())

		card := parkedFacts(
			OpenParkSleeping, "topic--echo-sky-run.sleeping", "2026-11-30T18:00:00+01:00", true,
		)
		card.CallerRole = RoleAgent
		card.OperatorCardAnswered = true
		decision = DecideOpen(card)
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())
	})

	// The session id arrives in an unauthenticated header: a human role alone
	// (no live session in the registry) is not operator authority.
	ginkgo.It("refuses a human role whose session is not live", func() {
		facts := parkedFacts(
			OpenParkStopped, "running", "", true,
		)
		facts.CallerRole = RoleHuman
		decision := DecideOpen(facts)
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(OpenReasonParked))
	})

	// SC4: the operator's own session opens a stopped row with no force.
	ginkgo.It("opens a parked row for the operator session with no force", func() {
		facts := parkedFacts(
			OpenParkStopped, "running", "", false,
		)
		facts.CallerRole = RoleHuman
		facts.CallerLive = true
		decision := DecideOpen(facts)
		gomega.Expect(decision.Verdict.Branch).NotTo(gomega.Equal(OpenBranchRefused))
		gomega.Expect(decision.ParkOverride).NotTo(gomega.BeNil())
	})

	ginkgo.It("opens an unparked subject unchanged", func() {
		decision := DecideOpen(factsFor(OpenKindTopic, "Echo Sky Run", nil))
		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchCreate))
		gomega.Expect(decision.ParkOverride).To(gomega.BeNil())
	})
})
