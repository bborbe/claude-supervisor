// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type boardCloseRecorder struct {
	closed  []string
	reasons map[string]string
}

func (r *boardCloseRecorder) Close(_ context.Context, itemID string) error {
	r.closed = append(r.closed, itemID)
	return nil
}

func (r *boardCloseRecorder) CloseWithReason(_ context.Context, itemID, reason string) error {
	r.closed = append(r.closed, itemID)
	if r.reasons == nil {
		r.reasons = map[string]string{}
	}
	r.reasons[itemID] = reason
	return nil
}

var _ = ginkgo.Describe("BoardDelivery.closeExitedWorkerCards", func() {
	ginkgo.It("closes an exited own worker's card and leaves a foreign and a live one open", func() {
		dir, err := os.MkdirTemp("", "board-close-*")
		gomega.Expect(err).To(gomega.BeNil())
		defer func() { _ = os.RemoveAll(dir) }()

		own := "11111111-1111-4111-8111-111111111111"
		foreign := "22222222-2222-4222-8222-222222222222"
		live := "33333333-3333-4333-8333-333333333333"
		// Only the own session has a record under this daemon's root.
		gomega.Expect(os.MkdirAll(filepath.Join(dir, own), 0o700)).To(gomega.Succeed())
		gomega.Expect(
			os.WriteFile(filepath.Join(dir, own, "record.json"), []byte("{}"), 0o600),
		).To(gomega.Succeed())

		exitZero := 0
		closer := &boardCloseRecorder{}
		delivery := &BoardDelivery{
			// The supervisor keeps exited records in its map, so the own session is
			// present with ExitCode set; the live one is present with it nil.
			Supervisor: &rosterSupervisor{sessions: []Session{
				{ID: own, ExitCode: &exitZero},
				{ID: live},
			}},
			SessionDir: func(id string) string { return filepath.Join(dir, id) },
			CardCloser: closer,
		}
		items := []BoardItem{
			{ItemID: "own-card", State: "open", ProducerID: own, AnswerMechanism: "permission"},
			{ItemID: "foreign-card", State: "open", ProducerID: foreign, AnswerMechanism: "permission"},
			{ItemID: "live-card", State: "open", ProducerID: live, AnswerMechanism: "permission"},
		}

		delivery.closeExitedWorkerCards(context.Background(), items)

		gomega.Expect(closer.closed).To(gomega.Equal([]string{"own-card"}))
		gomega.Expect(closer.reasons).To(gomega.Equal(map[string]string{
			"own-card": WorkerExitedCloseReason,
		}))
	})

	ginkgo.It("resolves a relayed card's subject through LivenessRef, not ProducerID", func() {
		dir, err := os.MkdirTemp("", "board-close-*")
		gomega.Expect(err).To(gomega.BeNil())
		defer func() { _ = os.RemoveAll(dir) }()

		worker := "44444444-4444-4444-8444-444444444444"
		relayingManager := "55555555-5555-4555-8555-555555555555"
		gomega.Expect(os.MkdirAll(filepath.Join(dir, worker), 0o700)).To(gomega.Succeed())
		gomega.Expect(
			os.WriteFile(filepath.Join(dir, worker, "record.json"), []byte("{}"), 0o600),
		).To(gomega.Succeed())

		exitZero := 0
		closer := &boardCloseRecorder{}
		delivery := &BoardDelivery{
			// The relaying manager is still live; the worker exited (present in the
			// list with ExitCode set, because exited records are never removed).
			Supervisor: &rosterSupervisor{sessions: []Session{
				{ID: relayingManager},
				{ID: worker, ExitCode: &exitZero},
			}},
			SessionDir: func(id string) string { return filepath.Join(dir, id) },
			CardCloser: closer,
		}
		items := []BoardItem{{
			ItemID: "relayed-card", State: "open",
			ProducerID: relayingManager, LivenessRef: "owner:" + worker, AnswerMechanism: "permission",
		}}

		delivery.closeExitedWorkerCards(context.Background(), items)

		gomega.Expect(closer.closed).To(gomega.Equal([]string{"relayed-card"}))
		gomega.Expect(closer.reasons).To(gomega.Equal(map[string]string{
			"relayed-card": WorkerExitedCloseReason,
		}))
	})

	ginkgo.It("leaves an exited worker's decision cards open and closes its permission card and notices", func() {
		worker := "66666666-6666-4666-8666-666666666666"
		exitZero := 0
		closer := &boardCloseRecorder{}
		delivery := &BoardDelivery{
			Supervisor: &rosterSupervisor{sessions: []Session{{ID: worker, ExitCode: &exitZero}}},
			SessionDir: func(id string) string { return id },
			CardCloser: closer,
		}
		card := func(id, mechanism, class string) BoardItem {
			return BoardItem{
				ItemID: id, State: "open", ProducerID: worker,
				AnswerMechanism: mechanism, InterruptClass: class,
			}
		}
		items := []BoardItem{
			card("approve", "message", "approve"),
			card("pick", "message", "pick"),
			card("permission", "permission", "approve"),
			card("park-notice", "message", "ack"),
			card("compact-notice", "ack", "ack"),
			card("unknown-class", "message", ""),
		}

		delivery.closeExitedWorkerCards(context.Background(), items)

		gomega.Expect(closer.closed).To(gomega.Equal([]string{
			"permission", "park-notice", "compact-notice", "unknown-class",
		}))
		// Only the permission card carries the new reason; every other card
		// class keeps the empty close.
		gomega.Expect(closer.reasons).To(gomega.Equal(map[string]string{
			"permission": WorkerExitedCloseReason,
		}))
	})

	ginkgo.It("does not touch an already answered card", func() {
		worker := "77777777-7777-4777-8777-777777777777"
		exitZero := 0
		closer := &boardCloseRecorder{}
		delivery := &BoardDelivery{
			Supervisor: &rosterSupervisor{sessions: []Session{{ID: worker, ExitCode: &exitZero}}},
			SessionDir: func(id string) string { return id },
			CardCloser: closer,
		}
		items := []BoardItem{
			{
				ItemID: "answered-held", State: "open", ProducerID: worker,
				AnswerMechanism: "permission", AnsweredAt: "2026-12-23T12:00:00Z",
			},
			{
				ItemID: "answered-state", State: "answered", ProducerID: worker,
				AnswerMechanism: "permission",
			},
		}

		delivery.closeExitedWorkerCards(context.Background(), items)

		gomega.Expect(closer.closed).To(gomega.BeEmpty())
		gomega.Expect(closer.reasons).To(gomega.BeEmpty())
	})

	// New wrapper + old store: the old store ignores the unknown `reason` field
	// and runs its arm-less Close, which answers 409 for a tier-manager held
	// permission card. The wrapper fails safely — no panic, card stays open.
	ginkgo.It("fails safely when an old store answers 409 to the reason-bearing close", func() {
		worker := "88888888-8888-4888-8888-888888888888"
		exitZero := 0
		var bodies []map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies = append(bodies, body)
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","message":"manager-tier gate closed before dispatch"}}`))
		}))
		defer server.Close()
		delivery := &BoardDelivery{
			Supervisor: &rosterSupervisor{sessions: []Session{{ID: worker, ExitCode: &exitZero}}},
			SessionDir: func(id string) string { return id },
			CardCloser: NewAttentionReasonCloser(server.URL, nil),
		}
		items := []BoardItem{{
			ItemID: "card-1", State: "open", ProducerID: worker,
			AnswerMechanism: "permission", InterruptClass: "approve",
		}}

		delivery.closeExitedWorkerCards(context.Background(), items)

		gomega.Expect(bodies).To(gomega.HaveLen(1))
		gomega.Expect(bodies[0]["reason"]).To(gomega.Equal(WorkerExitedCloseReason))
	})
})

// settleAnsweringSupervisor is rosterSupervisor with Answer wired, so a settle
// spec does not hit the roster fake's "not used by the roster" panic.
type settleAnsweringSupervisor struct {
	rosterSupervisor
}

func (s *settleAnsweringSupervisor) Answer(context.Context, string, string, Answer) error {
	return nil
}

var _ = ginkgo.Describe("BoardDelivery.settle", func() {
	ginkgo.It("closes the card it settled, so the store stops serving a gate whose park is gone", func() {
		store := &fakeBoardStore{}
		delivery := &BoardDelivery{Supervisor: &settleAnsweringSupervisor{}, Store: store}
		item := BoardItem{
			ItemID: "card-1", State: "open", AnswerMechanism: "permission",
			ProducerID: "11111111-1111-4111-8111-111111111111",
			Decision:   "allow", ResolvedBy: "operator",
		}
		session := &Session{ID: item.ProducerID, Mode: "headless"}
		question := Question{RequestID: "req-1", Kind: AnswerKindPermission, ToolName: "Bash"}

		gomega.Expect(delivery.settle(context.Background(), item, session, question, "permission")).
			To(gomega.Succeed())
		gomega.Expect(store.answers).To(gomega.ContainElement("card-1=supervisor:allow"))
		gomega.Expect(store.answerRequestIDs).To(gomega.ContainElement("req-1"))
	})
})
