// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("MessageDelivery", func() {
	ginkgo.Describe("MessageDeliveryText", func() {
		ginkgo.It("names the card and the chosen answer", func() {
			item := Item{ItemID: "i1"}
			gomega.Expect(MessageDeliveryText(item, "done")).To(gomega.Equal(
				"Answer to your attention card i1: done"))
		})

		ginkgo.It("returns empty for an empty answer", func() {
			gomega.Expect(MessageDeliveryText(Item{ItemID: "i1"}, "")).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("ShellQuote", func() {
		ginkgo.It("wraps plain text in single quotes", func() {
			gomega.Expect(ShellQuote("sess-1")).To(gomega.Equal("'sess-1'"))
		})

		ginkgo.It("escapes an embedded single quote", func() {
			gomega.Expect(ShellQuote("It's done")).To(gomega.Equal(`'It'\''s done'`))
		})
	})

	ginkgo.Describe("headlessHandback", func() {
		ginkgo.It("matches the sent:false hand-back", func() {
			gomega.Expect(headlessHandback(`{"delivered":false,"sent":false,"name":"claude-1"}`)).
				To(gomega.BeTrue())
		})

		ginkgo.It("does not match an uncertain delivery", func() {
			gomega.Expect(headlessHandback(`{"delivered":null,"delivery":"unknown"}`)).
				To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("DeliverMessageAnswer", func() {
		ginkgo.It("delivers the text to the producer session", func() {
			var gotSession, gotText string
			cfg := Config{Deliver: func(_ context.Context, sessionID, text string) (int, string) {
				gotSession, gotText = sessionID, text
				return 0, "delivered"
			}}
			delivered, why := DeliverMessageAnswer(
				context.Background(), cfg, Item{ItemID: "i1", ProducerID: "sess-1"}, "done")
			gomega.Expect(delivered).To(gomega.BeTrue())
			gomega.Expect(why).To(gomega.BeEmpty())
			gomega.Expect(gotSession).To(gomega.Equal("sess-1"))
			gomega.Expect(gotText).To(gomega.Equal("Answer to your attention card i1: done"))
		})

		ginkgo.It("reports the channel failure", func() {
			cfg := Config{Deliver: func(_ context.Context, _, _ string) (int, string) {
				return 1, "REFUSED: session exited"
			}}
			delivered, why := DeliverMessageAnswer(
				context.Background(), cfg, Item{ItemID: "i1", ProducerID: "sess-1"}, "done")
			gomega.Expect(delivered).To(gomega.BeFalse())
			gomega.Expect(why).To(gomega.Equal("deliver-message exited 1: REFUSED: session exited"))
		})

		ginkgo.It("refuses an empty answer value", func() {
			delivered, why := DeliverMessageAnswer(
				context.Background(), Config{}, Item{ItemID: "i1", ProducerID: "sess-1"}, "")
			gomega.Expect(delivered).To(gomega.BeFalse())
			gomega.Expect(why).To(gomega.Equal("no answer value to deliver"))
		})

		ginkgo.It("refuses a card with no producer session", func() {
			delivered, why := DeliverMessageAnswer(
				context.Background(), Config{}, Item{ItemID: "i1"}, "done")
			gomega.Expect(delivered).To(gomega.BeFalse())
			gomega.Expect(why).To(gomega.Equal("card carries no producer session"))
		})
	})
})
