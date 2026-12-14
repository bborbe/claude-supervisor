// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("OpenCards pass memo", func() {
	// Every subject of a pass builds its card from the same open-card list, so the
	// read is memoised for the pass. Rebuilding it per subject was the daemon's
	// largest allocation term (595 MB cum of a 122 MB/s rate, 2026-12-11).
	It("serves the memo instead of reading the feed again", func() {
		cfg := Config{FeedDir: "/nonexistent-feed-dir-that-must-not-be-read"}
		cfg.cards = &cardsMemo{read: true, cards: []FeedRecord{{ItemID: "from-the-memo"}}}

		cards, err := OpenCards(context.Background(), cfg)
		Expect(err).To(BeNil())
		Expect(cards).To(HaveLen(1))
		Expect(cards[0].ItemID).To(Equal("from-the-memo"))
	})

	It("reads once and answers the same list on the second call", func() {
		cfg := Config{}
		cfg.cards = &cardsMemo{}

		first, err := OpenCards(context.Background(), cfg)
		Expect(err).To(BeNil())
		Expect(cfg.cards.read).To(BeTrue(), "the first call must fill the memo")

		second, err := OpenCards(context.Background(), cfg)
		Expect(err).To(BeNil())
		Expect(second).To(Equal(first))
		Expect(cfg.cards.cards).To(Equal(first))
	})

	It("reads per call when no pass memo is set", func() {
		cfg := Config{}
		Expect(cfg.cards).To(BeNil())

		_, err := OpenCards(context.Background(), cfg)
		Expect(err).To(BeNil())
	})
})
