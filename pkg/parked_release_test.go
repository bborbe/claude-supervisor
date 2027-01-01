// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// guardedReopener refuses a resume through the supervisor's own hold guard, the
// chokepoint every open funnels through.
type guardedReopener struct {
	recordingReopener
	guard *supervisor
}

func (r *guardedReopener) Reopen(ctx context.Context, row FlaggedRow) error {
	if err := r.guard.refuseHeld(ctx, row.SessionID); err != nil {
		return err
	}
	return r.recordingReopener.Reopen(ctx, row)
}

// saveHookStore runs before between the gate's read of the baseline and its write.
type saveHookStore struct {
	ParkedStore
	before func()
}

func (s *saveHookStore) Save(ctx context.Context, key string, baseline ParkedBaseline) error {
	s.before()
	return s.ParkedStore.Save(ctx, key, baseline)
}

var _ = ginkgo.Describe("a released park", func() {
	const futureCloser = "🟡 WAITING\n⏰ Ends: 2026-12-28T09:00:00Z — the soak window closes"
	var (
		ctx         context.Context
		start       time.Time
		clock       libtime.CurrentDateTime
		sessionsDir string
		parkedDir   string
		defers      *recordingDefer
		reopener    *guardedReopener
		tick        *FlaggedTick
		row         FlaggedRow
	)
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		start = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		clock = libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(start))
		sessionsDir, parkedDir = ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir()
		defers = &recordingDefer{}
		reopener = &guardedReopener{guard: newReserveTestSupervisor()}
		// The row as the tick reads it once the page's defer_date is cleared.
		row = parkedRow(parkedGateSessionID, "Parked")
	})
	closes := func(text string) { writeSessionCloser(sessionsDir, parkedGateSessionID, text) }
	release := func() {
		gomega.Expect(ReleasePark(ctx, sessionsDir, parkedDir, parkedGateSessionID, clock.Now().Time())).
			To(gomega.Succeed())
	}
	// run ticks once and returns what it opened, checking first that the read-only
	// verdict the openable endpoint computes agrees.
	run := func() []string {
		gate := deferGate(sessionsDir, parkedDir, clock, defers)
		gate.Cards = CardProbe{Cards: &tickParkedCards{
			ids: map[string]struct{}{parkedGateSessionID: {}},
			// The card entry's declaration names its item id, so the open card is
			// matched by id rather than by the row's session.
			cards: []BoardItem{{
				ItemID:     "09da8ab55138f4059c7a928d6da35978",
				ProducerID: parkedGateSessionID,
			}},
		}}
		gate.PRs = PRProbe{Runner: &recordingRunner{out: []byte(`{"headRefOid":"abc","reviewDecision":"","state":"OPEN"}`)}}
		_, evaluated := gate.Evaluate(ctx, row)
		tick = newTick(staticSource{rows: []FlaggedRow{row}}, reopener, &recordingCaps{})
		tick.Now, tick.Parked = clock, gate
		result, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		if len(result.Opened) > 0 {
			gomega.Expect(evaluated).To(gomega.BeFalse())
		}
		return result.Opened
	}

	ginkgo.It("opens the row on the next tick and writes no defer_date back", func() {
		closes(futureCloser)
		release()
		gomega.Expect(run()).To(gomega.Equal([]string{row.Key()}))
		gomega.Expect(defers.calls).To(gomega.BeEmpty())
	})
	ginkgo.It("without the release the same row is held and deferred again", func() {
		closes(futureCloser)
		gomega.Expect(run()).To(gomega.BeEmpty())
		gomega.Expect(defers.calls).To(gomega.HaveLen(1))
	})
	ginkgo.It("releases a park the gate has already recorded", func() {
		closes(futureCloser)
		gomega.Expect(run()).To(gomega.BeEmpty())
		release()
		gomega.Expect(run()).To(gomega.Equal([]string{row.Key()}))
		gomega.Expect(defers.calls).To(gomega.HaveLen(1), "only the write before the release")
	})
	ginkgo.It("is spent by the open: the identical closer parks again", func() {
		closes(futureCloser)
		release()
		gomega.Expect(run()).To(gomega.HaveLen(1))
		gomega.Expect(NewParkedStore(parkedDir).Load(ctx, row.Key())).To(gomega.BeNil())
		gomega.Expect(NewParkedStore(parkedDir).Load(ctx, releaseKey(row.SessionID))).To(gomega.BeNil())
		gomega.Expect(run()).To(gomega.BeEmpty())
		gomega.Expect(defers.calls).To(gomega.HaveLen(1))
	})
	ginkgo.DescribeTable("lasts under an hour from now",
		func(age time.Duration, opened int) {
			closes(futureCloser)
			release()
			clock.SetNow(libtime.DateTime(start.Add(age)))
			gomega.Expect(run()).To(gomega.HaveLen(opened))
		},
		ginkgo.Entry("59 minutes", 59*time.Minute, 1),
		ginkgo.Entry("60 minutes", time.Hour, 0),
		ginkgo.Entry("30 seconds ahead", -30*time.Second, 1),
		ginkgo.Entry("72 hours ahead", -72*time.Hour, 0),
	)
	ginkgo.It("counts when it lands while the gate probes", func() {
		closes(futureCloser)
		gate := deferGate(sessionsDir, parkedDir, clock, defers)
		gate.Clocks = ClockProbe{Now: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			release()
			return clock.Now()
		})}
		_, held := gate.Hold(ctx, row)
		gomega.Expect(held).To(gomega.BeFalse())
		gomega.Expect(defers.calls).To(gomega.BeEmpty())
	})
	ginkgo.DescribeTable("survives the tick's own write of the baseline",
		func(closer, phase string) {
			row.Phase = phase
			closes(closer)
			gate := deferGate(sessionsDir, parkedDir, clock, nil)
			gate.Store = &saveHookStore{ParkedStore: gate.Store, before: release}
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue(), "the tick decided before the release")
			gomega.Expect(run()).To(gomega.Equal([]string{row.Key()}))
		},
		ginkgo.Entry("declared park", futureCloser, "execution"),
		ginkgo.Entry("no declaration", "all good", "planning"),
	)
	ginkgo.It("is spent by an open that something else freed", func() {
		closes(futureCloser)
		release()
		deferGate(sessionsDir, parkedDir, clock, defers).Opened(ctx, row)
		gomega.Expect(run()).To(gomega.BeEmpty())
	})
	ginkgo.It("does not cover a different closer", func() {
		closes(futureCloser)
		release()
		closes("⏰ Ends: 2026-12-29T09:00:00Z — another window")
		gomega.Expect(run()).To(gomega.BeEmpty())
	})
	ginkgo.It("does not cover another session under the same key", func() {
		closes(futureCloser)
		release()
		store := NewParkedStore(parkedDir)
		record := store.Load(ctx, releaseKey(row.SessionID))
		record.SessionID = "other"
		gomega.Expect(store.Save(ctx, releaseKey(row.SessionID), *record)).To(gomega.Succeed())
		gomega.Expect(run()).To(gomega.BeEmpty())
	})
	ginkgo.DescribeTable("covers every park but a card",
		func(closer, phase, held string, opened int) {
			row.Phase = phase
			closes(closer)
			gate := deferGate(sessionsDir, parkedDir, clock, defers)
			gate.Cards = CardProbe{Cards: &tickParkedCards{
				ids: map[string]struct{}{parkedGateSessionID: {}},
				// The card declaration names its item id, so the open card is
				// matched by id rather than by the row's session.
				cards: []BoardItem{{
					ItemID:     "09da8ab55138f4059c7a928d6da35978",
					ProducerID: parkedGateSessionID,
				}},
			}}
			gate.PRs = PRProbe{Runner: &recordingRunner{out: []byte(`{"headRefOid":"abc","reviewDecision":"","state":"OPEN"}`)}}
			reason, isHeld := gate.Evaluate(ctx, row)
			gomega.Expect(isHeld).To(gomega.BeTrue(), "the control: held without a release")
			gomega.Expect(reason).To(gomega.HavePrefix(held))
			release()
			gomega.Expect(run()).To(gomega.HaveLen(opened))
		},
		ginkgo.Entry("pull request", "⏰ Ends: bborbe/nuke#12", "execution", "parked-on-pr", 1),
		ginkgo.Entry("event without a deadline", "⏰ Ends: the vendor calls", "execution", "parked-until", 1),
		ginkgo.Entry("no declaration", "all good", "planning", "held-no-park", 1),
		ginkgo.Entry("card", "⏰ Ends: attention card 09da8ab55138f4059c7a928d6da35978 is answered",
			"execution", "parked-on-card", 0),
	)
	ginkgo.It("does not get a row past an operator hold", func() {
		closes(futureCloser)
		release()
		reopener.guard.hold = func(context.Context, string) (HoldState, string) {
			return HoldHeld, "operator hand-resume"
		}
		gomega.Expect(run()).To(gomega.BeEmpty())
		gomega.Expect(reopener.snapshot()).To(gomega.BeEmpty())
		reopener.guard.hold = nil
		gomega.Expect(run()).To(gomega.HaveLen(1), "the refused open did not spend the release")
	})
	ginkgo.It("leaves the gates before the closer alone", func() {
		closes(futureCloser)
		release()
		row.BlockedBy = []string{"[[B]]"}
		gomega.Expect(run()).To(gomega.BeEmpty())
		row.BlockedBy, row.Refused = nil, []string{"agent-set-flag"}
		gomega.Expect(run()).To(gomega.BeEmpty())
	})
	ginkgo.It("writes nothing for a session that has no closer", func() {
		release()
		gomega.Expect(NewParkedStore(parkedDir).Load(ctx, releaseKey(row.SessionID))).To(gomega.BeNil())
	})
	ginkgo.It("reports a store it cannot write", func() {
		closes(futureCloser)
		blocked := filepath.Join(parkedDir, "file")
		gomega.Expect(os.WriteFile(blocked, nil, 0o600)).To(gomega.Succeed())
		gomega.Expect(ReleasePark(ctx, sessionsDir, blocked, parkedGateSessionID, start)).
			To(gomega.MatchError(gomega.ContainSubstring("release park of session")))
	})
})
