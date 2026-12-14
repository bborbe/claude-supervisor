// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("boardOpenCards.OpenSessionIDs drops the no-decision probe class", func() {
	ginkgo.It("excludes every topic-rung-probe- card and keeps every report and park", func() {
		store := &fakeBoardStore{items: []BoardItem{
			// The probe class, matched by the dedup-key prefix.
			{ItemID: "p1", ProducerID: "11111111-1111-4111-8111-111111111111", DedupKey: "topic-rung-probe-2026-12-13-01", AnswerMechanism: "ack"},
			// A second, differently-named probe: the exclusion is a class, not a literal.
			{ItemID: "p2", ProducerID: "22222222-2222-4222-8222-222222222222", DedupKey: "topic-rung-probe-verify-1", AnswerMechanism: "ack"},
			// A session-shaped report — the keep control SC2 requires.
			{ItemID: "r1", ProducerID: "33333333-3333-4333-8333-333333333333", DedupKey: "stalled-row", AnswerMechanism: "ack"},
			// A static-producer report — OpenSessionIDs keeps every producer id.
			{ItemID: "r2", ProducerID: "claude-wrapper-broken-rows-private-personal", DedupKey: "broken-rows", AnswerMechanism: "ack"},
			// A park: re-registration — deliberately kept: excluding it would flip CardProbe to answered.
			{ItemID: "k1", ProducerID: "44444444-4444-4444-8444-444444444444", DedupKey: "park:abcdef12", AnswerMechanism: "message"},
		}}
		ids, err := NewBoardOpenCards(store).OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(ids).NotTo(gomega.HaveKey("11111111-1111-4111-8111-111111111111"))
		gomega.Expect(ids).NotTo(gomega.HaveKey("22222222-2222-4222-8222-222222222222"))
		gomega.Expect(ids).To(gomega.HaveKey("33333333-3333-4333-8333-333333333333"))
		gomega.Expect(ids).To(gomega.HaveKey("claude-wrapper-broken-rows-private-personal"))
		gomega.Expect(ids).To(gomega.HaveKey("44444444-4444-4444-8444-444444444444"))
	})

	ginkgo.It("keeps a card whose dedup key is empty", func() {
		store := &fakeBoardStore{items: []BoardItem{
			{ItemID: "x", ProducerID: "55555555-5555-4555-8555-555555555555"},
		}}
		ids, err := NewBoardOpenCards(store).OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(ids).To(gomega.HaveKey("55555555-5555-4555-8555-555555555555"))
	})
})
