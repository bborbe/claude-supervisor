// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The measured case (2027-01-02, worker b045f1c5): the worker ended its turn
// with an `approve:` card open and no `⏰ Ends:` line, the stop path kept it
// (`keeping worker — open-card`), and the tick nudged it two minutes later while
// the card was still unanswered. These specs drive the real park gate over that
// closer, a task row in execution with an open box (the stall gate owns the
// no-declaration hold there, so the park gate used to yield and the nudge fired)
// and an idle held child.
var _ = ginkgo.Describe("flagged tick: own open operator card", func() {
	const (
		ownSessionID = "123e4567-e89b-12d3-a456-426614174020"
		otherID      = "123e4567-e89b-12d3-a456-426614174021"
		// The two measured settled cards, open on the board after a manager
		// answered them.
		settledCardA = "c88d51b2b81d65db991ef570766247db"
		settledCardB = "f49259f537d42a17e8162614ea3d975a"
	)
	base := time.Date(2027, 1, 2, 0, 18, 36, 0, time.UTC)
	ctx := context.Background()

	// measuredCloser is the shape worker b045f1c5 ended on: a waiting verb and a
	// `⏰ Next:` line, no `⏰ Ends:` line.
	measuredCloser := "🟡 WAITING\n" +
		"👤 You: approve: card 2553faa96be57d124977721c111c02f5 — run it\n" +
		"⏰ Next: operator answers card 2553faa9…"

	// openQuestion is one unanswered card the row's own session posted.
	openQuestion := func() BoardItem {
		return BoardItem{
			ItemID:         "2553faa96be57d124977721c111c02f5",
			State:          "open",
			ProducerID:     ownSessionID,
			LivenessRef:    "owner:" + ownSessionID,
			InterruptClass: "approve",
		}
	}

	// ownCardRow is a task row in execution with an open box, the shape whose
	// no-declaration hold the stall gate owns.
	ownCardRow := func(liveness string) FlaggedRow {
		row := rowWith("agent", SpawnModeHeadless, "A Worker Waiting for an Answer")
		row.SessionID = ownSessionID
		row.Liveness = liveness
		row.Phase = "execution"
		row.Met = "0/3"
		row.Branch = "resume"
		return row
	}

	// newOwnCardTick builds a tick wired to the REAL park gate over the measured
	// closer, with the card reader and an idle held child the caller controls.
	newOwnCardTick := func(cards *tickParkedCards) (*FlaggedTick, *recordingSupervisor) {
		sessionsDir := ginkgo.GinkgoT().TempDir()
		parkedDir := ginkgo.GinkgoT().TempDir()
		writeSessionCloser(sessionsDir, ownSessionID, measuredCloser)
		supervisor := &recordingSupervisor{held: map[string]*Session{}}
		clock := fixedNow(base)
		reopener := NewFlaggedReopener(
			supervisor, &recordingSpawner{}, testVaults(), &recordingLedger{}, clock,
		)
		tick := newTick(staticSource{rows: []FlaggedRow{ownCardRow("UNKNOWN")}}, reopener, &recordingCaps{})
		tick.Now = clock
		tick.Idle = reopener.(FlaggedIdleNudger)
		tick.Parked = NewParkedGate(sessionsDir, parkedDir, cards, &recordingRunner{}, clock)
		return tick, supervisor
	}

	holdIdle := func(supervisor *recordingSupervisor) {
		supervisor.held[ownSessionID] = &Session{ID: ownSessionID, State: StateIdle}
	}

	ginkgo.It("does not nudge an idle worker while its own card is open, with no ⏰ Ends: line", func() {
		cards := &tickParkedCards{cards: []BoardItem{openQuestion()}}
		tick, supervisor := newOwnCardTick(cards)
		holdIdle(supervisor)

		result := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})

		fmt.Printf("line=%s sent=%v\n", result.Line(), supervisor.sent())
		gomega.Expect(result.Nudged).To(gomega.BeEmpty())
		gomega.Expect(supervisor.sent()).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.Equal(
			[]string{ownCardRow("UNKNOWN").Key() + ": " + string(ParkedOnCard)},
		))
		gomega.Expect(result.Line()).To(gomega.ContainSubstring("skipped_by_reason=parked-on-card:1"))
	})

	ginkgo.It("does not reopen an absent row while its own card is open", func() {
		cards := &tickParkedCards{cards: []BoardItem{openQuestion()}}
		tick, _ := newOwnCardTick(cards)

		result := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("ABSENT")})

		gomega.Expect(result.Opened).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.Equal(
			[]string{ownCardRow("ABSENT").Key() + ": " + string(ParkedOnCard)},
		))
	})

	ginkgo.It("nudges the idle worker again within one check after the card is answered", func() {
		cards := &tickParkedCards{cards: []BoardItem{openQuestion()}}
		tick, supervisor := newOwnCardTick(cards)
		holdIdle(supervisor)

		held := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})
		gomega.Expect(held.Nudged).To(gomega.BeEmpty())

		// The operator answered: the card leaves the unanswered set.
		cards.cards = nil
		holdIdle(supervisor)
		continued := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})

		gomega.Expect(continued.Nudged).To(gomega.Equal([]string{ownCardRow("UNKNOWN").Key()}))
		gomega.Expect(supervisor.sent()).To(gomega.HaveLen(1))
	})

	ginkgo.It("reopens the absent row within one check after the card is answered", func() {
		cards := &tickParkedCards{cards: []BoardItem{openQuestion()}}
		tick, _ := newOwnCardTick(cards)

		held := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("ABSENT")})
		gomega.Expect(held.Opened).To(gomega.BeEmpty())

		cards.cards = nil
		continued := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("ABSENT")})

		gomega.Expect(continued.Opened).To(gomega.ConsistOf(ownSessionID))
	})

	ginkgo.It("still nudges an idle worker whose session has no open question of its own", func() {
		foreign := openQuestion()
		foreign.ProducerID = otherID
		foreign.LivenessRef = "owner:" + otherID
		cards := &tickParkedCards{cards: []BoardItem{foreign}}
		tick, supervisor := newOwnCardTick(cards)
		holdIdle(supervisor)

		result := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})

		gomega.Expect(result.Nudged).To(gomega.Equal([]string{ownCardRow("UNKNOWN").Key()}))
	})

	ginkgo.DescribeTable("a settled card still shown open does not hold its worker",
		func(card BoardItem) {
			cards := &tickParkedCards{cards: []BoardItem{card}}
			tick, supervisor := newOwnCardTick(cards)
			holdIdle(supervisor)

			result := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})

			gomega.Expect(result.Nudged).To(gomega.Equal([]string{ownCardRow("UNKNOWN").Key()}))
		},
		ginkgo.Entry("a manager-answered permission card (answered_at set, no answer value)",
			BoardItem{
				ItemID: settledCardA, State: "open", ProducerID: ownSessionID,
				LivenessRef: "session:" + ownSessionID, InterruptClass: "approve",
				AnsweredAt: "2027-01-02T00:02:04.002288Z",
				AnsweredBy: "supervisor", ResolvedBy: "39502b61-23bf-49b1-b6b9-4b9caf0105bc",
			}),
		ginkgo.Entry("an operator-answered pick card (answer value present)",
			BoardItem{
				ItemID: settledCardB, State: "open", ProducerID: ownSessionID,
				LivenessRef: "session:" + ownSessionID, InterruptClass: "pick",
				AnsweredAt: "2027-01-02T01:06:47.002821Z",
				AnsweredBy: "operator",
				Answer:     &BoardAnswer{Kind: "option", Value: "run it"},
				ResolvedBy: "39502b61-23bf-49b1-b6b9-4b9caf0105bc",
			}),
		ginkgo.Entry("an ack card that only informs",
			BoardItem{
				ItemID: "7b0377a403ff255249ce59ce2e465ba1", State: "open",
				ProducerID: ownSessionID, InterruptClass: "ack",
			}),
		ginkgo.Entry("a card with no interrupt class (not a decision)",
			BoardItem{
				ItemID: "09da8ab55138f4059c7a928d6da35978", State: "open",
				ProducerID: ownSessionID,
			}),
	)

	ginkgo.It("nudges as today when the card store cannot be read", func() {
		cards := &tickParkedCards{err: stderrors.New("store unavailable")}
		tick, supervisor := newOwnCardTick(cards)
		holdIdle(supervisor)

		result := tick.tickFromRows(ctx, []FlaggedRow{ownCardRow("UNKNOWN")})

		// An unreadable store must not freeze every row: the tick behaves as it
		// did before the own-card hold existed and nudges.
		gomega.Expect(result.Nudged).To(gomega.Equal([]string{ownCardRow("UNKNOWN").Key()}))
	})

	ginkgo.It("reports the same own-card hold on the read-only Evaluate path", func() {
		cards := &tickParkedCards{cards: []BoardItem{openQuestion()}}
		tick, _ := newOwnCardTick(cards)

		reason, held := tick.Parked.Evaluate(ctx, ownCardRow("ABSENT"))

		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(string(ParkedOnCard)))

		cards.cards = nil
		_, held = tick.Parked.Evaluate(ctx, ownCardRow("ABSENT"))
		gomega.Expect(held).To(gomega.BeFalse())
	})
})
