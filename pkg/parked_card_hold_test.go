// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The measured case: on 2027-01-01 the flagged tick reopened a row whose
// defer_date had passed while an operator card for its task was still open.
// The card was posted by the Fleet Manager session, not by the worker's own
// session, so the session-keyed card probe found no card for the row and
// reported the wait satisfied.
const (
	parkedCardHoldRowSession     = "ceaa8620-a0e4-4fb4-8ca2-533c53162779"
	parkedCardHoldManagerSession = "84e40109-8376-4202-8949-4b02529be70c"
	parkedCardHoldCardID         = "952a0064f49d98908d06d284a1f2d8cc"
	parkedCardHoldPastDeferDate  = "2027-01-01T17:00:00+01:00"
)

// parkedCardHoldCloser is the measured closer verbatim: it names the card id the
// row waits on.
const parkedCardHoldCloser = "⏰ Ends:   operator answer on card " +
	parkedCardHoldCardID + " (attention card, pollable)"

var _ = ginkgo.Describe("parked card hold by declared card id", func() {
	ctx := context.Background()
	// 2027-01-01T16:00:00Z is 17:00:00+01:00 — the measured defer_date instant.
	base := time.Date(2027, 1, 1, 16, 0, 0, 0, time.UTC)

	measuredRow := func() FlaggedRow {
		row := parkedRow(parkedCardHoldRowSession, "Add Observability Metrics for Agent Platform")
		row.DeferDate = parkedCardHoldPastDeferDate
		return row
	}

	ginkgo.It("holds a row whose operator card was posted by another session for three ticks", func() {
		cards := &tickParkedCards{cards: []BoardItem{{
			ItemID:     parkedCardHoldCardID,
			ProducerID: parkedCardHoldManagerSession,
			State:      "open",
		}}}
		tick := newTickWithParkedGate(
			[]FlaggedRow{measuredRow()},
			map[string]string{parkedCardHoldRowSession: parkedCardHoldCloser},
			cards, &recordingRunner{}, fixedNow(base),
		)

		for n := 1; n <= 3; n++ {
			result, err := tick.Tick(ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			fmt.Printf("tick=%d %s\n", n, result.Line())
			gomega.Expect(result.Opened).To(gomega.BeEmpty())
			gomega.Expect(result.Line()).To(gomega.ContainSubstring("skipped_by_reason=parked-on-card:1"))
		}
	})

	ginkgo.It("reopens within one tick after the card is answered", func() {
		cards := &tickParkedCards{cards: []BoardItem{{
			ItemID:     parkedCardHoldCardID,
			ProducerID: parkedCardHoldManagerSession,
			State:      "open",
		}}}
		tick := newTickWithParkedGate(
			[]FlaggedRow{measuredRow()},
			map[string]string{parkedCardHoldRowSession: parkedCardHoldCloser},
			cards, &recordingRunner{}, fixedNow(base),
		)

		first, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=1 %s\n", first.Line())
		gomega.Expect(first.Opened).To(gomega.BeEmpty())

		// The operator answers the card: it leaves the open set.
		cards.cards = nil
		second, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=2 %s\n", second.Line())
		gomega.Expect(second.Opened).To(gomega.ConsistOf(parkedCardHoldRowSession))
	})

	ginkgo.It("reopens a row with a reached date and no open card", func() {
		cards := &tickParkedCards{}
		tick := newTickWithParkedGate(
			[]FlaggedRow{measuredRow()},
			map[string]string{parkedCardHoldRowSession: parkedCardHoldCloser},
			cards, &recordingRunner{}, fixedNow(base),
		)

		first, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=1 %s\n", first.Line())
		gomega.Expect(first.Opened).To(gomega.ConsistOf(parkedCardHoldRowSession))
	})

	ginkgo.It("holds while any named card is open and opens when all are answered", func() {
		secondCardID := "dacb3975297ae99a388fee24c605e311"
		cards := &tickParkedCards{cards: []BoardItem{
			{ItemID: parkedCardHoldCardID, ProducerID: parkedCardHoldManagerSession, State: "open"},
			{ItemID: secondCardID, ProducerID: parkedCardHoldManagerSession, State: "open"},
		}}
		tick := newTickWithParkedGate(
			[]FlaggedRow{measuredRow()},
			map[string]string{parkedCardHoldRowSession: "⏰ Ends:   operator answer on card " +
				parkedCardHoldCardID + " / " + secondCardID + " (attention cards, pollable)"},
			cards, &recordingRunner{}, fixedNow(base),
		)

		first, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=1 %s\n", first.Line())
		gomega.Expect(first.Opened).To(gomega.BeEmpty())

		// One card answered, the other still open: the wait is not over.
		cards.cards = []BoardItem{{
			ItemID:     secondCardID,
			ProducerID: parkedCardHoldManagerSession,
			State:      "open",
		}}
		second, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=2 %s\n", second.Line())
		gomega.Expect(second.Opened).To(gomega.BeEmpty())

		cards.cards = nil
		third, err := tick.Tick(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fmt.Printf("tick=3 %s\n", third.Line())
		gomega.Expect(third.Opened).To(gomega.ConsistOf(parkedCardHoldRowSession))
	})
})
