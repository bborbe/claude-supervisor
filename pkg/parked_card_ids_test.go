// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("parked card ids", func() {
	ginkgo.It("parses the card ids a parked declaration names", func() {
		declaration, parked := ClassifyParked(parkedCardHoldCloser)
		gomega.Expect(parked).To(gomega.BeTrue())
		gomega.Expect(declaration.Class).To(gomega.Equal(ParkedOnCard))
		gomega.Expect(declaration.CardIDs).To(gomega.Equal([]string{parkedCardHoldCardID}))
		fmt.Printf("declaration=%s card_ids=%v\n", declaration.Text, declaration.CardIDs)

		two, parked := ClassifyParked(
			"⏰ Ends:   operator answer on card ca2f8e4e9265d2c8100d46cfeb686890 / " +
				"dacb3975297ae99a388fee24c605e311 or flagged tick re-opening the task at " +
				"2027-01-01T20:20:00+01:00 (attention cards, defer_date clock)",
		)
		gomega.Expect(parked).To(gomega.BeTrue())
		gomega.Expect(two.CardIDs).To(gomega.Equal([]string{
			"ca2f8e4e9265d2c8100d46cfeb686890",
			"dacb3975297ae99a388fee24c605e311",
		}))

		// A short card prefix names no item id, so the probe falls back to the row's
		// own session.
		short, parked := ClassifyParked("⏰ Ends: card 3f9a1c7e answered")
		gomega.Expect(parked).To(gomega.BeTrue())
		gomega.Expect(short.CardIDs).To(gomega.BeEmpty())
		fmt.Printf("short card ids=%v\n", short.CardIDs)
	})
})
