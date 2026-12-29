// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("TypingTurns", func() {
	var (
		ctx   context.Context
		f     *tabFixture
		turns TypingTurns
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		f = newTabFixture()
		turns = NewTypingTurns(f.registry, f.locks)
	})

	ginkgo.It("keeps the inbox from typing until the turn is returned", func() {
		turn, err := turns.Take(ctx, tabSessionID, time.Hour)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
		_, err = turns.Take(ctx, tabSessionID, time.Hour)
		gomega.Expect(err).To(gomega.MatchError(ErrTypingTurnTaken))
		other, err := turns.Take(ctx, otherTabSessionID, time.Hour)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(turns.Return(tabSessionID, other)).To(gomega.BeFalse())
		gomega.Expect(turns.Return(tabSessionID, turn)).To(gomega.BeTrue())
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(turns.Return(otherTabSessionID, other)).To(gomega.BeTrue())
	})

	ginkgo.It("ends a turn nobody returns, and a late return does not end the next one", func() {
		lost, err := turns.Take(ctx, tabSessionID, time.Millisecond)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var next string
		gomega.Eventually(func() error {
			next, err = turns.Take(ctx, tabSessionID, time.Hour)
			return err
		}, "5s", "5ms").Should(gomega.Succeed())
		gomega.Expect(turns.Return(tabSessionID, lost)).To(gomega.BeFalse())
		_, err = turns.Take(ctx, tabSessionID, time.Hour)
		gomega.Expect(err).To(gomega.MatchError(ErrTypingTurnTaken))
		gomega.Expect(turns.Return(tabSessionID, next)).To(gomega.BeTrue())
	})

	ginkgo.It("knows live tab sessions only", func() {
		for _, id := range []string{"33333333-2222-4333-8444-555555555555", "44444444-2222-4333-8444-555555555555"} {
			_, err := turns.Take(ctx, id, time.Hour)
			gomega.Expect(err).To(gomega.MatchError(ErrSessionNotFound))
		}
	})
})
