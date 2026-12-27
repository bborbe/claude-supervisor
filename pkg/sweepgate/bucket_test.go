// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixedNow is the literal clock every classification spec pins. No spec reads the
// wall clock.
var fixedNow = time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)

var _ = ginkgo.Describe("classifies every bucket in the reference order", func() {
	emptyHolds := map[string]Hold{}

	type testCase struct {
		task  Task
		label string
		key   string
	}

	cases := []testCase{
		{Task{Status: "completed"}, "✅ done", "done"},
		{Task{Status: "aborted"}, "✅ done · aborted", "done"},
		{Task{Status: "hold"}, "⏸️ blocked/hold", "hold"},
		{Task{Status: "backlog"}, "—", "backlog"},
		{Task{Status: "in_progress", Phase: "human_review"},
			"⌛ waiting-on-human", "waiting"},
		{Task{Status: "in_progress", Liveness: LivenessParked},
			"⌛ waiting-on-human", "waiting"},
		{Task{Status: "in_progress", Phase: "todo"}, "⌛ waiting-approval", "approval"},
		{Task{Status: "in_progress", ExternalWait: true},
			"⌛ waiting-external", "external"},
		{Task{Status: "in_progress", InFlight: true}, "🔄 progressing", "progressing"},
		{Task{Status: "in_progress", DeclaredWaitActive: true},
			"⌛ waiting-declared", "declared"},
		{Task{Status: "in_progress", UnregisteredPark: true},
			"⌛ parked-on-unregistered-gate", "unregistered"},
		{Task{Status: "in_progress", Phase: "execution", Role: "human"},
			"👤 YOURS", "yours"},
		{Task{Status: "in_progress", Phase: "execution", Stuck: true},
			"⚠️ problem", "problem"},
		{Task{Status: "next", Liveness: LivenessLive}, "🔄 progressing", "progressing"},
		{Task{Status: "next", BlockedUpstream: true},
			"⏸️ blocked/upstream", "upstream"},
		{Task{Status: "next"}, "🚀 ready-to-start", "ready"},
		{Task{Status: "in_progress", Phase: "execution", Session: "dead-session"},
			"🔄 progressing", "progressing"},
		{Task{Status: "weird", Phase: "unknown"}, "—", "other"},
	}

	for _, tc := range cases {
		tc := tc
		ginkgo.It("classifies "+tc.key+" "+tc.label, func() {
			label, key := Bucket(fixedNow, emptyHolds, tc.task)
			gomega.Expect(label).To(gomega.Equal(tc.label))
			gomega.Expect(key).To(gomega.Equal(tc.key))
		})
	}

	ginkgo.It("labels an operator-flagged todo as ordinary work", func() {
		task := Task{Status: "in_progress", Phase: "todo", OperatorFlagged: true}
		label, key := Bucket(fixedNow, emptyHolds, task)
		gomega.Expect(label).To(gomega.Equal("🔄 progressing"))
		gomega.Expect(key).To(gomega.Equal("progressing"))
	})
})

var _ = ginkgo.Describe("offers an empty-id execution row", func() {
	emptyHolds := map[string]Hold{}

	ginkgo.It("offers a sessionless in_progress execution row as ready-to-start", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "in_progress", Phase: "execution"})
		gomega.Expect(label).To(gomega.Equal("🚀 ready-to-start"))
		gomega.Expect(key).To(gomega.Equal("ready"))
	})

	ginkgo.It("names the blocker when the row is held upstream", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "in_progress", Phase: "execution", BlockedUpstream: true})
		gomega.Expect(label).To(gomega.Equal("⏸️ blocked/upstream"))
		gomega.Expect(key).To(gomega.Equal("upstream"))
	})

	ginkgo.It("keeps a live owner on progressing", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "in_progress", Phase: "execution", Liveness: LivenessLive})
		gomega.Expect(label).To(gomega.Equal("🔄 progressing"))
		gomega.Expect(key).To(gomega.Equal("progressing"))
	})

	ginkgo.It("keeps a dead recorded session on the orphan path, not the offer", func() {
		// The control shape: the same row with any recorded id is not the offer.
		for _, task := range []Task{
			{Status: "in_progress", Phase: "execution", Session: "dead-session"},
			{Status: "in_progress", Phase: "execution", SessionIDs: []string{"dead-session"}},
		} {
			label, key := Bucket(fixedNow, emptyHolds, task)
			gomega.Expect(label).To(gomega.Equal("🔄 progressing"))
			gomega.Expect(key).To(gomega.Equal("progressing"))
		}
	})

	ginkgo.It("keeps a next row with no phase ready", func() {
		label, key := Bucket(fixedNow, emptyHolds, Task{Status: "next"})
		gomega.Expect(label).To(gomega.Equal("🚀 ready-to-start"))
		gomega.Expect(key).To(gomega.Equal("ready"))
	})

	ginkgo.It("keeps a planning row ready", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "in_progress", Phase: "planning"})
		gomega.Expect(label).To(gomega.Equal("🚀 ready-to-start"))
		gomega.Expect(key).To(gomega.Equal("ready"))
	})
})

var _ = ginkgo.Describe("renders the held overlay with reason and age", func() {
	held := func(age time.Duration, stamp string) map[string]Hold {
		heldAt := stamp
		if stamp == "" {
			heldAt = fixedNow.Add(-age).UTC().Format(heldAtFormat)
		}
		return map[string]Hold{"held-session": {Reason: "operator parked it", HeldAt: heldAt}}
	}

	ginkgo.It("renders a hold under an hour in minutes", func() {
		label, key := Bucket(fixedNow, held(12*time.Minute, ""),
			Task{Status: "in_progress", Session: "held-session"})
		gomega.Expect(label).To(gomega.Equal("⏸️ HELD — operator parked it · 12m"))
		gomega.Expect(key).To(gomega.Equal("progressing"))
	})

	ginkgo.It("renders a hold under a day in hours", func() {
		label, _ := Bucket(fixedNow, held(4*time.Hour, ""),
			Task{Status: "in_progress", Session: "held-session"})
		gomega.Expect(label).To(gomega.Equal("⏸️ HELD — operator parked it · 4h"))
	})

	ginkgo.It("renders a hold of days in days", func() {
		label, _ := Bucket(fixedNow, held(72*time.Hour, ""),
			Task{Status: "in_progress", Session: "held-session"})
		gomega.Expect(label).To(gomega.Equal("⏸️ HELD — operator parked it · 3d"))
	})

	ginkgo.It("renders an unreadable stamp as a question mark", func() {
		label, _ := Bucket(fixedNow, held(0, "not-a-timestamp"),
			Task{Status: "in_progress", Session: "held-session"})
		gomega.Expect(label).To(gomega.Equal("⏸️ HELD — operator parked it · ?"))
	})

	ginkgo.It("leaves an unheld control row alone", func() {
		label, key := Bucket(fixedNow, map[string]Hold{},
			Task{Status: "completed", Session: "not-held"})
		gomega.Expect(label).To(gomega.Equal("✅ done"))
		gomega.Expect(key).To(gomega.Equal("done"))
	})
})

var _ = ginkgo.Describe("keeps the digest blind to the render-only flags", func() {
	ginkgo.It("does not move when every render-only flag is set", func() {
		base := []Task{{
			Name: "Alpha", Status: "in_progress", Phase: "execution",
			Session: "session-alpha", ProgressHash: "progress-alpha",
		}}
		flagged := []Task{{
			Name: "Alpha", Status: "in_progress", Phase: "execution",
			Session: "session-alpha", ProgressHash: "progress-alpha",
			InFlight: true, ExternalWait: true, DeclaredWaitActive: true,
			UnregisteredPark: true, FeedGate: true, BlockedUpstream: true,
			BlockedByUnmet: []string{"Blocker"},
		}}
		gomega.Expect(Digest(flagged)).To(gomega.Equal(Digest(base)))
	})
})

var _ = ginkgo.Describe("detects a row held from outside", func() {
	ginkgo.It("treats parked, blocked, deferred and declared as waiting", func() {
		gomega.Expect(IsWaiting(fixedNow, Task{Liveness: LivenessParked})).To(gomega.BeTrue())
		gomega.Expect(IsWaiting(fixedNow, Task{BlockedUpstream: true})).To(gomega.BeTrue())
		gomega.Expect(IsWaiting(fixedNow, Task{DeferDate: "2099-01-01"})).
			To(gomega.BeTrue())
		gomega.Expect(IsWaiting(fixedNow, Task{DeclaredWaitActive: true})).
			To(gomega.BeTrue())
		gomega.Expect(IsWaiting(fixedNow, Task{})).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("reads defer_date as defer-until", func() {
	// fixedNow is 2026-11-18 12:00 local. The timed values are derived from it so
	// the table holds in every zone.
	ginkgo.DescribeTable("IsDeferred",
		func(deferDate string, want bool) {
			gomega.Expect(IsDeferred(fixedNow, Task{DeferDate: deferDate})).To(gomega.Equal(want))
		},
		ginkgo.Entry("same-day future instant is deferred",
			fixedNow.Add(72*time.Minute).Format(time.RFC3339), true),
		ginkgo.Entry("same-day future instant in another offset is deferred",
			fixedNow.Add(72*time.Minute).UTC().Format(time.RFC3339), true),
		ginkgo.Entry("same-day past instant is not deferred",
			fixedNow.Add(-2*time.Minute).Format(time.RFC3339), false),
		ginkgo.Entry("the instant now is not deferred",
			fixedNow.Format(time.RFC3339), false),
		ginkgo.Entry("future-date instant is deferred",
			fixedNow.Add(30*time.Hour).Format(time.RFC3339), true),
		ginkgo.Entry("past-date instant is not deferred",
			fixedNow.Add(-30*time.Hour).Format(time.RFC3339), false),
		ginkgo.Entry("fractional-second future instant is deferred",
			fixedNow.Add(72*time.Minute).Format(time.RFC3339Nano), true),
		ginkgo.Entry("offset-less future datetime is local wall-clock",
			"2026-11-18T13:12:00", true),
		ginkgo.Entry("offset-less past datetime is local wall-clock",
			"2026-11-18T11:58:00", false),
		ginkgo.Entry("bare date today is not deferred", "2026-11-18", false),
		ginkgo.Entry("bare date tomorrow is deferred", "2026-11-19", true),
		ginkgo.Entry("bare date yesterday is not deferred", "2026-11-17", false),
		ginkgo.Entry("midnight-UTC today is not deferred", "2026-11-18T00:00:00Z", false),
		ginkgo.Entry("midnight-UTC tomorrow is deferred", "2026-11-19T00:00:00Z", true),
		ginkgo.Entry("double-quoted future instant is deferred",
			`"`+fixedNow.Add(72*time.Minute).Format(time.RFC3339)+`"`, true),
		ginkgo.Entry("double-quoted past instant is not deferred",
			`"`+fixedNow.Add(-2*time.Minute).Format(time.RFC3339)+`"`, false),
		ginkgo.Entry("single-quoted bare date tomorrow is deferred", `'2026-11-19'`, true),
		ginkgo.Entry("quoted bare date today is not deferred", `"2026-11-18"`, false),
		ginkgo.Entry("garbage is not deferred", "not-a-date", false),
		ginkgo.Entry("empty is not deferred", "", false),
		ginkgo.Entry("unparseable with a future date prefix keeps the prefix rule",
			"2026-11-19 # note", true),
		ginkgo.Entry("unparseable with today's date prefix keeps the prefix rule",
			"2026-11-18 # note", false),
	)

	ginkgo.It("keeps midnight-UTC a calendar date, never an instant", func() {
		// Half past midnight local on the 19th: on a UTC+ host the instant
		// 2026-11-19T00:00:00Z is still ahead, the calendar date is today.
		now := time.Date(2026, 11, 19, 0, 30, 0, 0, time.Local)
		gomega.Expect(IsDeferred(now, Task{DeferDate: "2026-11-19T00:00:00Z"})).To(gomega.BeFalse())
		gomega.Expect(IsDeferred(now, Task{DeferDate: "2026-11-19"})).To(gomega.BeFalse())
	})

	ginkgo.It("keeps a same-day park waiting until its wake", func() {
		wake := fixedNow.Add(72 * time.Minute).Format(time.RFC3339)
		gomega.Expect(IsWaiting(fixedNow, Task{DeferDate: wake})).To(gomega.BeTrue())
		gomega.Expect(DeferredOverlay(fixedNow, Task{DeferDate: wake}, "progressing")).
			To(gomega.BeTrue())
		gomega.Expect(IsWaiting(fixedNow.Add(73*time.Minute), Task{DeferDate: wake})).
			To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("DeferredBeyond", func() {
	const floor = 15 * time.Minute

	ginkgo.DescribeTable("reports a defer with more than the floor left",
		func(deferDate string, want bool) {
			gomega.Expect(DeferredBeyond(fixedNow, Task{DeferDate: deferDate}, floor)).
				To(gomega.Equal(want))
		},
		ginkgo.Entry("a timed defer 20 minutes out is beyond a 15-minute floor",
			fixedNow.Add(20*time.Minute).Format(time.RFC3339), true),
		ginkgo.Entry("a timed defer exactly at the floor is not beyond",
			fixedNow.Add(floor).Format(time.RFC3339), false),
		ginkgo.Entry("a timed defer 10 minutes out is within the floor",
			fixedNow.Add(10*time.Minute).Format(time.RFC3339), false),
		ginkgo.Entry("a past instant is not beyond",
			fixedNow.Add(-2*time.Minute).Format(time.RFC3339), false),
		ginkgo.Entry("a bare date tomorrow resolves at local midnight, beyond the floor",
			"2026-11-19", true),
		ginkgo.Entry("a bare date today is not deferred at all", "2026-11-18", false),
		ginkgo.Entry("garbage is not beyond", "not-a-date", false),
		ginkgo.Entry("empty is not beyond", "", false),
	)

	ginkgo.It("keeps a day-granular defer within the floor when local midnight is close", func() {
		// 23:50 local, the next calendar date resolves in ten minutes — inside the
		// floor, so a row parked for "tomorrow" is not auto-closed for ten minutes.
		late := time.Date(2026, 11, 18, 23, 50, 0, 0, time.Local)
		gomega.Expect(DeferredBeyond(late, Task{DeferDate: "2026-11-19"}, floor)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("refuses", func() {
	emptyHolds := map[string]Hold{}

	ginkgo.It("refuses a non-live owner the ready offer", func() {
		// A live owner is on the row; the offer belongs to an unowned row.
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "next", Liveness: LivenessLive})
		gomega.Expect(label).To(gomega.Equal("🔄 progressing"))
		gomega.Expect(key).To(gomega.Equal("progressing"))
	})

	ginkgo.It("refuses a spawn offer to a non-spawnable role", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "next", Phase: "execution", Role: "manager"})
		gomega.Expect(label).To(gomega.Equal("👤 YOURS"))
		gomega.Expect(key).To(gomega.Equal("yours"))
	})

	ginkgo.It("refuses the problem cell to a waiting row", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "in_progress", Phase: "execution", Stuck: true,
				Liveness: LivenessParked})
		gomega.Expect(label).To(gomega.Equal("⌛ waiting-on-human"))
		gomega.Expect(key).To(gomega.Equal("waiting"))
	})

	ginkgo.It("refuses the deferred overlay to a definitive disposition", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "completed", DeferDate: "2099-01-01"})
		gomega.Expect(label).To(gomega.Equal("✅ done"))
		gomega.Expect(key).To(gomega.Equal("done"))
	})

	ginkgo.It("refuses an action to a held row", func() {
		holds := map[string]Hold{"held-session": {
			Reason: "operator parked it",
			HeldAt: fixedNow.Add(-time.Hour).UTC().Format(heldAtFormat),
		}}
		label, key := Bucket(fixedNow, holds,
			Task{Status: "next", Session: "held-session"})
		gomega.Expect(label).To(gomega.Equal("⏸️ HELD — operator parked it · 1h"))
		gomega.Expect(key).To(gomega.Equal("ready"))
	})

	ginkgo.It("refuses a spawn offer to an unapproved row", func() {
		label, key := Bucket(fixedNow, emptyHolds,
			Task{Status: "next", Phase: "todo"})
		gomega.Expect(label).To(gomega.Equal("⌛ waiting-approval"))
		gomega.Expect(key).To(gomega.Equal("approval"))
	})
})
