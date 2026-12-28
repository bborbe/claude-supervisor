// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// boardSupervisor is a Supervisor whose List and Answer are the only methods the
// delivery path reaches. The embedded interface supplies the rest and panics if
// a test ever drives a method it did not fake, which is the signal we want.
type boardSupervisor struct {
	Supervisor
	sessions  []Session
	listErr   error
	answerErr error
	answered  []Answer
	// answeredIDs records the session id each answer was sent to, so a spec can
	// assert the routing target rather than only that something was answered.
	answeredIDs []string
}

func (b *boardSupervisor) List(ctx context.Context) ([]Session, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	return b.sessions, nil
}

func (b *boardSupervisor) Get(ctx context.Context, id string) (*Session, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	for index := range b.sessions {
		if b.sessions[index].ID == id {
			session := b.sessions[index]
			return &session, nil
		}
	}
	return nil, ErrSessionNotFound
}

func (b *boardSupervisor) Answer(
	ctx context.Context,
	id string,
	requestID string,
	answer Answer,
) error {
	if b.answerErr != nil {
		return b.answerErr
	}
	b.answered = append(b.answered, answer)
	b.answeredIDs = append(b.answeredIDs, id)
	return nil
}

// boardStore is the attention store in memory.
type fakeBoardStore struct {
	items   []BoardItem
	getErr  error
	openErr error
	// hiddenFromOpen removes an item from Open's answer while Get still serves
	// it, so a test can exercise the closed-card read path.
	hiddenFromOpen map[string]bool
	getCalls       int
	attempts       []string
	// carriers records the carrier of each recorded attempt, so a spec can assert
	// the reason suffix (`:park-gone`) rather than only the outcome.
	carriers []string
	targets  []string
	// reasons records each attempt's own words, so a spec can assert WHICH
	// condition fired rather than only that one did.
	reasons   []string
	openCalls int
	answers   []string
	// answerRequestIDs records the request id each close named, so a spec can
	// assert the card was stamped with the gate it settled rather than only that
	// something answered it.
	answerRequestIDs []string
	// answerInvocationIDs records the invocation id each close named, so a spec can
	// assert the claim-mismatch retry reposted with the item's invocation rather than
	// only that it retried.
	answerInvocationIDs []string
	// answerErrs is a per-call queue consumed before answerErr, so a spec can make
	// the first Answer fail (a claim-mismatch 409) and the retry succeed.
	answerErrs []error
	answerErr  error
}

func (s *fakeBoardStore) Open(ctx context.Context) ([]BoardItem, error) {
	s.openCalls++
	if len(s.hiddenFromOpen) == 0 {
		return s.items, s.openErr
	}
	items := make([]BoardItem, 0, len(s.items))
	for _, item := range s.items {
		if !s.hiddenFromOpen[item.ItemID] {
			items = append(items, item)
		}
	}
	return items, s.openErr
}

func (s *fakeBoardStore) Answer(
	ctx context.Context,
	itemID string,
	answeredBy string,
	resolvedBy string,
	decision string,
	requestID string,
	invocationID string,
) error {
	s.answers = append(s.answers, itemID+"="+answeredBy+":"+decision)
	s.answerRequestIDs = append(s.answerRequestIDs, requestID)
	s.answerInvocationIDs = append(s.answerInvocationIDs, invocationID)
	if len(s.answerErrs) > 0 {
		err := s.answerErrs[0]
		s.answerErrs = s.answerErrs[1:]
		if err != nil {
			return err
		}
	}
	return s.answerErr
}

func (s *fakeBoardStore) Get(ctx context.Context, itemID string) (BoardItem, error) {
	s.getCalls++
	if s.getErr != nil {
		return BoardItem{}, s.getErr
	}
	for _, item := range s.items {
		if item.ItemID == itemID {
			return item, nil
		}
	}
	return BoardItem{}, stderrors.New("no such item " + itemID)
}

func (s *fakeBoardStore) RecordAttempt(
	ctx context.Context,
	itemID string,
	carrier string,
	outcome string,
	targetSession string,
	reason string,
) error {
	s.attempts = append(s.attempts, itemID+"="+outcome)
	s.carriers = append(s.carriers, carrier)
	s.targets = append(s.targets, targetSession)
	s.reasons = append(s.reasons, reason)
	return nil
}

// fakeAnswerTier is an AnswerTierResolver whose verdict is fixed. `seen` records
// the answerer the board arm passed, so a blank one — which the real probe
// rejects — fails a test rather than silently disabling the rule.
type fakeAnswerTier struct {
	tier    AnswerTier
	failure string
	seen    *string
}

func (f fakeAnswerTier) Resolve(
	ctx context.Context,
	worker string,
	answerer string,
) (AnswerTier, string) {
	if f.seen != nil {
		*f.seen = answerer
	}
	return f.tier, f.failure
}

// parkedSession is one headless child holding a permission park.
func parkedSession(mode string) *Session {
	return &Session{
		ID:        "session-1",
		Cwd:       "/tmp",
		Mode:      mode,
		StartedAt: time.Now(),
		Question: &Question{
			RequestID:   "req-1",
			ToolName:    "Bash",
			Kind:        AnswerKindPermission,
			Input:       map[string]any{"command": "ls -la"},
			RequestedAt: time.Now(),
		},
	}
}

func permissionItem(resolvedBy string) BoardItem {
	return BoardItem{
		ItemID:          "item-1",
		State:           "answered",
		AnswerMechanism: "permission",
		ProducerID:      "session-1",
		Decision:        "allow",
		ResolvedBy:      resolvedBy,
		Payload:         "Bash: ls -la",
	}
}

var _ = ginkgo.Describe("board delivery", func() {
	ginkgo.Describe("the arm guard", func() {
		// ⚠️ A permission approval EXECUTES a command. This is the one class a
		// scripted click must not be able to take, so the refusal is pinned here
		// rather than left to the integration drill.
		ginkgo.It("refuses a permission answer for a non-headless producer with no resolved_by", func() {
			session := parkedSession("")
			answer, ok := answerFor(permissionItem(""), "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeFalse())
			gomega.Expect(answer).To(gomega.Equal(Answer{}))
		})

		ginkgo.It("releases a headless producer's park", func() {
			session := parkedSession("headless")
			answer, ok := answerFor(permissionItem(""), "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(answer.Behavior).To(gomega.Equal("allow"))
			gomega.Expect(answer.Kind).To(gomega.Equal(AnswerKindPermission))
		})

		ginkgo.It("releases a non-headless producer's park when the item carries resolved_by", func() {
			session := parkedSession("")
			answer, ok := answerFor(permissionItem("operator"), "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(answer.Behavior).To(gomega.Equal("allow"))
		})

		ginkgo.It("refuses an item that carries no decision", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.Decision = "maybe"

			_, ok := answerFor(item, "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("freshness", func() {
		ginkgo.It("refuses an answer that predates the park it would settle", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.CreatedAt = session.Question.RequestedAt.Add(-time.Hour).Format(time.RFC3339)

			_, ok := answerFor(item, "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("settles an answer given during the park", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.CreatedAt = session.Question.RequestedAt.Add(time.Second).Format(time.RFC3339)

			_, ok := answerFor(item, "permission", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("request identity", func() {
		// ⚠️ A producer runs many parks over its life. A card answering an earlier
		// gate must never settle the current one, and the current-park lookup alone
		// is a producer-level join that cannot tell them apart.
		ginkgo.It("refuses a card that names a gate other than the current park — park-gone reason and expired outcome", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.RequestID = "req-old"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			// The arm knows which condition fired, so it must say so — an empty
			// reason is what the handler turns into "reported failed without a
			// reason", the placeholder this change exists to stop producing.
			gomega.Expect(store.reasons).To(gomega.HaveLen(1))
			gomega.Expect(store.reasons[0]).To(gomega.Equal(
				"answer names gate req-old but the current park is req-1"))
		})

		ginkgo.It("records delivered for a park-gone card the wrapper already settled through answer_permission", func() {
			// answer_permission settled the park in-process (the answer reached the
			// worker) and closeSettledCard wrote answered_by: supervisor. The board
			// arm re-reads the closed card while the session is on a newer park —
			// recording park-gone/expired here counted a delivered answer as a
			// live-asker loss.
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("mgr-1")
			item.AnsweredBy = "supervisor"
			item.RequestID = "req-old"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			gomega.Expect(store.targets).To(gomega.Equal([]string{"session-1"}))
			gomega.Expect(store.reasons).To(gomega.HaveLen(1))
		})

		ginkgo.It("still records expired for a park-gone card the wrapper never settled", func() {
			// The never-delivered direction: a board answer whose park is gone and
			// which the wrapper never settled stays a loss. Only a card the wrapper
			// itself settled (answered_by: supervisor) records delivered.
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.AnsweredBy = "attention-board"
			item.RequestID = "req-old"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			gomega.Expect(store.targets).To(gomega.Equal([]string{"session-1"}))
		})

		ginkgo.It("settles a card that names the current gate", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.RequestID = "req-1"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
			// The record names the session the arm actually typed into: without it a
			// wrong-pane delivery is indistinguishable from a right one.
			gomega.Expect(store.targets).To(gomega.Equal([]string{"session-1"}))
		})

		ginkgo.It("records a terminal park-gone attempt when the owner holds no park — park-gone reason and expired outcome", func() {
			// The park the card answers is gone: the session has EXITED and holds
			// no question. A silent drop is indistinguishable from an answer no
			// carrier tried, so the refusal must be recorded.
			supervisor := &boardSupervisor{sessions: []Session{{ID: "session-1", Cwd: "/tmp", State: StateExited}}}
			item := permissionItem("")
			item.RequestID = "req-1"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			gomega.Expect(store.reasons).To(gomega.Equal([]string{"park gone — owner holds no park"}))
		})

		// ⚠️ The gone park is permanent and the store keeps serving the answered
		// card as open, so tick re-adds it on every pass. Without a per-item
		// terminal mark the arm re-posted an attempt record on every tick:
		// measured 2026-12-24, 21 expired attempt POSTs in 0.1 s at 22:20:36 CET,
		// repeating, each a separate attention-controller bbolt commit/fdatasync.
		ginkgo.It("records the terminal park-gone attempt once across ticks — no per-tick re-post", func() {
			supervisor := &boardSupervisor{sessions: []Session{{ID: "session-1", Cwd: "/tmp", State: StateExited}}}
			item := permissionItem("")
			item.RequestID = "req-1"
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			for i := 0; i < 10; i++ {
				delivery.tick(context.Background(), map[string]string{})
			}

			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			gomega.Expect(store.reasons).To(gomega.Equal([]string{"park gone — owner holds no park"}))
		})

		// The terminal budget is per item id: a second exited-owner card is still
		// recorded once, so a genuinely new attempt is never suppressed.
		ginkgo.It("still records a terminal park-gone attempt for a fresh exited-owner card", func() {
			supervisor := &boardSupervisor{sessions: []Session{
				{ID: "session-1", Cwd: "/tmp", State: StateExited},
				{ID: "session-2", Cwd: "/tmp", State: StateExited},
			}}
			first := permissionItem("")
			first.RequestID = "req-1"
			store := &fakeBoardStore{items: []BoardItem{first}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			delivery.tick(context.Background(), map[string]string{})

			second := permissionItem("")
			second.ItemID = "item-2"
			second.ProducerID = "session-2"
			second.RequestID = "req-2"
			store.items = append(store.items, second)
			delivery.tick(context.Background(), map[string]string{})

			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired", "item-2=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{
				"claude-wrapper:board:park-gone",
				"claude-wrapper:board:park-gone",
			}))
		})

		ginkgo.It("records NO park-gone attempt for a decision card answered after its worker exited", func() {
			// The attention-controller resumes the session to deliver this answer;
			// a terminal expired attempt would report it lost.
			for _, class := range []string{"approve", "pick"} {
				supervisor := &boardSupervisor{sessions: []Session{{ID: "session-1", Cwd: "/tmp", State: StateExited}}}
				item := permissionItem("")
				item.AnswerMechanism = "message"
				item.InterruptClass = class
				store := &fakeBoardStore{}
				delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

				err := delivery.deliver(context.Background(), item, "message")

				gomega.Expect(err).ToNot(gomega.HaveOccurred())
				gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
				gomega.Expect(store.attempts).To(gomega.BeEmpty(), "class=%s", class)
			}
		})

		ginkgo.It("records delivered for an exited owner's park-gone card the wrapper already settled", func() {
			// Same resolved-gate direction on the no-park branch: the wrapper settled
			// the park through answer_permission, so the exited owner's gone park is
			// not a delivery loss.
			supervisor := &boardSupervisor{sessions: []Session{{ID: "session-1", Cwd: "/tmp", State: StateExited}}}
			item := permissionItem("mgr-1")
			item.AnsweredBy = "supervisor"
			item.RequestID = "req-1"
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
			gomega.Expect(store.targets).To(gomega.Equal([]string{"session-1"}))
		})

		ginkgo.It("records NO park-gone attempt for a LIVE owner that holds no park right now", func() {
			// A live session between parks (a headless worker running a turn) is
			// not a gone park: the answer stays deliverable by the headless arm,
			// and recording park-gone/expired for a live owner is the defect.
			for _, state := range []State{StateStarting, StateGenerating, StateIdle} {
				supervisor := &boardSupervisor{sessions: []Session{{ID: "session-1", Cwd: "/tmp", State: state}}}
				item := permissionItem("")
				item.RequestID = "req-1"
				store := &fakeBoardStore{}
				delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

				err := delivery.deliver(context.Background(), item, "permission")

				gomega.Expect(err).ToNot(gomega.HaveOccurred())
				gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
				gomega.Expect(store.attempts).To(gomega.BeEmpty(), "state=%s", state)
			}
		})

		ginkgo.It("stays silent when the session is not this process's", func() {
			// Not this process's session: a non-owner must not record an attempt,
			// or ~N readers outvote the owner's real outcome.
			supervisor := &boardSupervisor{}
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), permissionItem(""), "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(store.attempts).To(gomega.BeEmpty())
		})

		// ⚠️ A card with no request id is joined by the call it displays. The
		// reported defect: the card for an EARLIER call of the same producer
		// released whatever park happened to be current.
		ginkgo.It("refuses a card that names no gate and shows an earlier call", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.Payload = "Bash: go test ./pkg/..."
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=failed"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-mismatch"}))
		})

		// The arm that answered is provenance, never the join: an answer written
		// by any path must be refused on the same command comparison.
		ginkgo.DescribeTable("refuses an unbound card showing an earlier call whatever arm answered it",
			func(answeredBy string) {
				supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
				item := permissionItem("")
				item.Payload = "Bash: go test ./pkg/..."
				item.AnsweredBy = answeredBy
				store := &fakeBoardStore{}
				delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

				gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
				gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
				gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-mismatch"}))
			},
			ginkgo.Entry("operator board click", "attention-board"),
			ginkgo.Entry("gate-answerer", GateAnswererAnsweredBy),
			ginkgo.Entry("manager answer", "manager"),
		)

		ginkgo.It("refuses a card whose call shares a leading stanza with the park's", func() {
			// Exact, never prefix: `ls -la` is a prefix of `ls -la /tmp`, and the
			// two calls are different parks of the same producer.
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.Payload = "Bash: ls -la /tmp"
			delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

			gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
		})

		ginkgo.It("settles a card that names no gate but shows the park's own call", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), permissionItem(""), "permission")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
		})

		ginkgo.It("settles a card whose command the hook redacted", func() {
			// The card carries the hook's `redact()` rendering, the park the raw
			// command. Refusing this would strand every credential-bearing gate.
			session := parkedSession("headless")
			session.Question.Input = map[string]any{
				"command": `curl -H "Authorization: Bearer abcdef123456" https://example.test`,
			}
			supervisor := &boardSupervisor{sessions: []Session{*session}}
			item := permissionItem("")
			item.Payload = `Bash: curl -H "Authorization: [REDACTED] https://example.test`
			delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

			gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
		})

		ginkgo.It("refuses a card whose call cannot be reproduced from the park", func() {
			// A tool whose detail the hook renders as a truncated JSON blob cannot
			// prove which call it shows; session match alone is not enough.
			session := parkedSession("headless")
			session.Question.ToolName = "Skill"
			session.Question.Input = map[string]any{"skill": "deploy", "args": ""}
			supervisor := &boardSupervisor{sessions: []Session{*session}}
			item := permissionItem("")
			item.Payload = `Skill: {"args": "", "skill": "deploy"}`
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-mismatch"}))
		})

		ginkgo.It("refuses a truncated card payload", func() {
			// The store cuts a payload at its own cap, so the tail is missing and
			// the call cannot be compared exactly.
			session := parkedSession("headless")
			session.Question.Input = map[string]any{"command": strings.Repeat("a", 2100)}
			supervisor := &boardSupervisor{sessions: []Session{*session}}
			item := permissionItem("")
			item.Payload = "Bash: " + strings.Repeat("a", 2000)
			delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

			gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
		})

		ginkgo.It("lets the request id decide alone when the card names its gate", func() {
			// A bound card is trusted on the id: the binding route compared the
			// command when it stamped the card.
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.RequestID = "req-1"
			item.Payload = "Bash: a different call the binding already joined"
			delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

			gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
		})

		ginkgo.It("refuses a message card that names a gate other than the current park", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.RequestID = "req-old"
			item.Answer = &BoardAnswer{Kind: "text", Value: "use the staging bucket"}
			store := &fakeBoardStore{}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			err := delivery.deliver(context.Background(), item, "message")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=expired"}))
			gomega.Expect(store.carriers).To(gomega.Equal([]string{"claude-wrapper:board:park-gone"}))
		})
	})

	ginkgo.Describe("the answering arm", func() {
		// The store is the only place the answerer is known: `answered_by` is
		// `supervisor:gate-answerer` for the gate-answerer and `attention-board`
		// for an operator click. `via` must carry that difference, or both read as
		// the shared `wrapper` constant.
		ginkgo.It("records via=gate-answerer for a gate-answerer answer and wrapper for a board answer", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			log := &capturingPermissionLog{}
			delivery := &BoardDelivery{
				Supervisor: supervisor,
				Store:      &fakeBoardStore{},
				Decider:    &PermissionDecider{Log: log},
			}

			gate := permissionItem("")
			gate.AnsweredBy = GateAnswererAnsweredBy
			gomega.Expect(delivery.deliver(context.Background(), gate, "permission")).To(gomega.Succeed())

			board := permissionItem("")
			board.AnsweredBy = "attention-board"
			gomega.Expect(delivery.deliver(context.Background(), board, "permission")).To(gomega.Succeed())

			gomega.Expect(log.records).To(gomega.HaveLen(2))
			gomega.Expect(log.records[0].Via).To(gomega.Equal("gate-answerer"))
			gomega.Expect(log.records[1].Via).To(gomega.Equal("wrapper"))
			gomega.Expect(log.records[0].Via).ToNot(gomega.Equal(log.records[1].Via))
		})
	})

	ginkgo.Describe("the message arm", func() {
		ginkgo.It("answers deny with the operator prefix, never allow", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.Answer = &BoardAnswer{Kind: "text", Value: "use the staging bucket"}

			answer, ok := answerFor(item, "message", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			// An allow would run an AskUserQuestion in a tty-less session, where it
			// waits and the worker exits unanswered.
			gomega.Expect(answer.Behavior).To(gomega.Equal("deny"))
			gomega.Expect(answer.Message).
				To(gomega.Equal(OperatorPrefix + " use the staging bucket"))
		})

		ginkgo.It("answers a manager's answer in the manager's voice, never the operator's", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.Answer = &BoardAnswer{
				Kind:     "text",
				Value:    "Manager answer, via supervisor: Approve",
				Answerer: "manager",
			}

			answer, ok := answerFor(item, "message", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(answer.Behavior).To(gomega.Equal("deny"))
			gomega.Expect(answer.Message).
				To(gomega.Equal("Manager answer, via supervisor: Approve"))
			gomega.Expect(answer.Message).NotTo(gomega.ContainSubstring("Operator answer"))
		})

		ginkgo.It("prefixes a bare manager label exactly once", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.Answer = &BoardAnswer{Kind: "option", Value: "Approve", Answerer: "manager"}

			answer, ok := answerFor(item, "message", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(answer.Message).
				To(gomega.Equal("Manager answer, via supervisor: Approve"))
		})

		ginkgo.It("answers an explicit operator answer exactly as before", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.Answer = &BoardAnswer{Kind: "text", Value: "use the staging bucket", Answerer: "operator"}

			answer, ok := answerFor(item, "message", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(answer.Message).
				To(gomega.Equal(OperatorPrefix + " use the staging bucket"))
		})

		ginkgo.It("refuses a message card with no answer content", func() {
			session := parkedSession("headless")
			item := permissionItem("")
			item.AnswerMechanism = "message"

			_, ok := answerFor(item, "message", *session.Question, session)

			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	// ⚠️ Tested at three ends plus the read-failure arm: a resolved manager
	// defers, no manager delivers, an unwired resolver delivers, and a probe read
	// failure delivers. The unwired case is what catches a nil field shipped to
	// production; "defer when unsure" would strand the worker on a 15-minute
	// auto-deny.
	ginkgo.Describe("the tier-aware question rule", func() {
		questionSession := func() *Session {
			session := parkedSession("headless")
			session.Question.Kind = AnswerKindQuestion
			session.Question.ToolName = "AskUserQuestion"
			return session
		}
		questionItem := func() BoardItem {
			item := permissionItem("")
			item.AnswerMechanism = "message"
			item.Answer = &BoardAnswer{Kind: "text", Value: "E2E-ALPHA"}
			return item
		}
		synchronous := func(f func()) { f() }

		ginkgo.It("defers to the manager channel when a manager is resolved", func() {
			supervisor := &boardSupervisor{sessions: []Session{*questionSession()}}
			var seen string
			delivery := &BoardDelivery{
				Supervisor: supervisor,
				AnswerTier: fakeAnswerTier{
					tier: AnswerTier{Expected: "mgr-1", Tier: "goal", Allowed: true},
					seen: &seen,
				},
				async: synchronous,
			}

			err := delivery.deliver(context.Background(), questionItem(), "message")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			// answer-tier.py exits 2 on a blank answerer, so a blank one here would
			// read as a probe failure and disable the rule in production.
			gomega.Expect(seen).ToNot(gomega.BeEmpty())
		})

		ginkgo.It("delivers when no manager is resolved (cannot-tell)", func() {
			supervisor := &boardSupervisor{sessions: []Session{*questionSession()}}
			delivery := &BoardDelivery{
				Supervisor: supervisor,
				AnswerTier: fakeAnswerTier{tier: AnswerTier{Tier: AnswerTierCannotTell}},
				async:      synchronous,
			}

			err := delivery.deliver(context.Background(), questionItem(), "message")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.answered[0].Behavior).To(gomega.Equal("deny"))
		})

		ginkgo.It("delivers when the resolver is unwired", func() {
			supervisor := &boardSupervisor{sessions: []Session{*questionSession()}}
			delivery := &BoardDelivery{Supervisor: supervisor, async: synchronous}

			err := delivery.deliver(context.Background(), questionItem(), "message")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
		})

		ginkgo.It("delivers when the probe cannot be read", func() {
			supervisor := &boardSupervisor{sessions: []Session{*questionSession()}}
			delivery := &BoardDelivery{
				Supervisor: supervisor,
				AnswerTier: fakeAnswerTier{failure: "probe down"},
				async:      synchronous,
			}

			err := delivery.deliver(context.Background(), questionItem(), "message")

			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
		})

		// ⚠️ SC2: the two arms must not both settle one park. The board arm sees
		// the answered message card first and must contribute NOTHING; the single
		// settle is the manager's `allow + answers`, which is the one that writes
		// `answerer_kind: manager` (pkg/roster_mcp.go recordQuestionAnswerer). A
		// second settle would be the deny+message arm overwriting the manager's.
		ginkgo.It("settles a question park exactly once when the manager channel answers", func() {
			session := questionSession()
			supervisor := &boardSupervisor{sessions: []Session{*session}}
			delivery := &BoardDelivery{
				Supervisor: supervisor,
				AnswerTier: fakeAnswerTier{tier: AnswerTier{Expected: "mgr-1", Tier: "goal", Allowed: true}},
				async:      synchronous,
			}

			// The board arm sees the answered message card and must not settle it.
			err := delivery.deliver(context.Background(), questionItem(), "message")
			gomega.Expect(err).ToNot(gomega.HaveOccurred())
			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())

			// The manager channel settles the park with allow + answers.
			err = supervisor.Answer(context.Background(), session.ID, session.Question.RequestID, Answer{
				Kind:     AnswerKindQuestion,
				Behavior: "allow",
				Answers:  map[string]string{"pick one": "Signal A"},
			})
			gomega.Expect(err).ToNot(gomega.HaveOccurred())

			// Exactly one settle, and it is the manager's — not the board's deny+message.
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.answered[0].Behavior).To(gomega.Equal("allow"))
			gomega.Expect(supervisor.answered[0].Answers).ToNot(gomega.BeNil())
		})
	})

	ginkgo.Describe("tick", func() {
		ginkgo.It("drops a settled item from the watch set", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			store := &fakeBoardStore{items: []BoardItem{permissionItem("")}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{}

			delivery.tick(context.Background(), watching)

			gomega.Expect(watching).To(gomega.BeEmpty())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
		})

		// ⚠️ Deleting before delivering would discard the operator's answer on a
		// transient failure and the park would fall through to its fail-open
		// timeout. The item must stay watched so the next tick retries it.
		ginkgo.It("keeps a failed delivery watched for the next tick", func() {
			supervisor := &boardSupervisor{
				sessions:  []Session{*parkedSession("headless")},
				answerErr: stderrors.New("transport hiccup"),
			}
			store := &fakeBoardStore{items: []BoardItem{permissionItem("")}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{}

			delivery.tick(context.Background(), watching)

			gomega.Expect(watching).To(gomega.HaveKey("item-1"))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=failed"}))
		})

		ginkgo.It("leaves a park alone when the store cannot be read", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			store := &fakeBoardStore{
				items:          []BoardItem{item},
				hiddenFromOpen: map[string]bool{item.ItemID: true},
				getErr:         stderrors.New("gone"),
			}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{item.ItemID: "permission"}

			delivery.tick(context.Background(), watching)

			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(watching).To(gomega.BeEmpty())
			gomega.Expect(store.getCalls).To(gomega.Equal(1))
		})

		ginkgo.It("reads a watched open item from the Open list without a per-item Get", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.State = "open"
			item.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{}

			delivery.tick(context.Background(), watching)

			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(store.getCalls).To(gomega.Equal(0))
			gomega.Expect(watching).To(gomega.BeEmpty())
		})

		ginkgo.It("falls back to Get for a watched closed card absent from Open", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.State = "closed"
			item.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
			store := &fakeBoardStore{
				items:          []BoardItem{item},
				hiddenFromOpen: map[string]bool{item.ItemID: true},
			}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{item.ItemID: "permission"}

			delivery.tick(context.Background(), watching)

			gomega.Expect(store.getCalls).To(gomega.Equal(1))
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(watching).To(gomega.BeEmpty())
		})

		// ⚠️ A HELD card — the store's ordinary shape for an answered permission
		// card it has not delivered yet — is `open` with `answered_at` set, NOT
		// `answered`. Reading state alone skipped it forever, and this arm is the
		// only channel an operator-tier headless park has: the controller's answer
		// route is tier-guarded and refuses it by design.
		ginkgo.It("settles a held card that is open with an answered_at", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.State = "open"
			item.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{}

			delivery.tick(context.Background(), watching)

			gomega.Expect(watching).To(gomega.BeEmpty())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.answered[0].Behavior).To(gomega.Equal("allow"))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
		})

		// ⚠️ A CLOSED card that carries an answer is still undelivered to this
		// process. The store closes a permission card once an arm observes the
		// answer, and that arm is often the child-side PermissionRequest hook —
		// which answers the CHILD, leaving the wrapper's own pending entry
		// unresolved. Skipping the card on the state alone let the hold run to its
		// deadline and record `decided_by=timeout decision=deny` on a park the
		// operator had already answered. Measured 2026-12-08 on gate
		// `dnfc19wabg5s`: answered 12:01:30.148878Z, no delivery attempt, timeout
		// deny 13:16:06.672 (latency 1020017 ms); the sibling `dnfdgn7x2cps` took
		// the delivered path and recorded `decided_by=store` with no timeout.
		ginkgo.It("settles a closed card that carries an answer", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.State = "closed"
			item.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{"item-1": "permission"}

			delivery.tick(context.Background(), watching)

			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.answered[0].Behavior).To(gomega.Equal("allow"))
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=delivered"}))
			gomega.Expect(watching).To(gomega.BeEmpty())
		})

		// ⚠️ The other half of that widening: the child-side hook may already have
		// settled the park, so `pending.Resolve` answers "already answered" (which
		// wraps ErrAnswerUnsupported). That is terminal, not transient — `tick`
		// keeps an errored item watched, so returning it as an error would re-read
		// and re-answer the same card every tick forever. The card must be dropped.
		ginkgo.It("drops a closed card whose park is already answered", func() {
			supervisor := &boardSupervisor{
				sessions:  []Session{*parkedSession("headless")},
				answerErr: ErrAnswerUnsupported,
			}
			item := permissionItem("")
			item.State = "closed"
			item.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{"item-1": "permission"}

			delivery.tick(context.Background(), watching)

			gomega.Expect(watching).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.Equal([]string{"item-1=failed"}))
		})

		// The other half of the same predicate: an open card that carries NO answer
		// is not ours. Settling it would answer a gate the operator never decided.
		ginkgo.It("leaves an open card with no answered_at alone", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.State = "open"
			item.AnsweredAt = ""
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}
			watching := map[string]string{}

			delivery.tick(context.Background(), watching)

			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.BeEmpty())
			gomega.Expect(watching).To(gomega.HaveKey("item-1"))
		})

		// ⚠️ A card whose gate is not the current park can never settle it, and
		// the store keeps serving it as open, so tick re-added it on every pass.
		// Without a budget the arm re-delivered it forever: measured 2026-12-11,
		// two stale cards wrote 68 lines in 5 s and the daemon log reached 1 GB.
		ginkgo.It("refuses a card naming another park at most MaxParkRefusals times, then marks it terminal", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			item := permissionItem("")
			item.RequestID = "req-old"
			store := &fakeBoardStore{items: []BoardItem{item}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			for i := 0; i < MaxParkRefusals+3; i++ {
				watching := map[string]string{}
				delivery.tick(context.Background(), watching)
				gomega.Expect(watching).To(gomega.BeEmpty())
			}

			gomega.Expect(supervisor.answered).To(gomega.BeEmpty())
			gomega.Expect(store.attempts).To(gomega.HaveLen(MaxParkRefusals))
			gomega.Expect(store.carriers[0]).To(gomega.Equal("claude-wrapper:board:park-gone"))
		})

		// The budget is per item id: a terminal card must not stop a fresh one
		// from being watched.
		ginkgo.It("keeps watching a fresh card after another is marked terminal", func() {
			supervisor := &boardSupervisor{sessions: []Session{*parkedSession("headless")}}
			stale := permissionItem("")
			stale.ItemID = "item-old"
			stale.RequestID = "req-old"
			store := &fakeBoardStore{items: []BoardItem{stale}}
			delivery := &BoardDelivery{Supervisor: supervisor, Store: store}

			for i := 0; i < MaxParkRefusals; i++ {
				delivery.tick(context.Background(), map[string]string{})
			}

			store.items = append(store.items, BoardItem{
				ItemID:          "item-new",
				State:           "open",
				AnswerMechanism: "permission",
				ProducerID:      "session-1",
				Payload:         "Bash: ls -la",
			})
			watching := map[string]string{}
			delivery.tick(context.Background(), watching)

			gomega.Expect(watching).To(gomega.HaveKey("item-new"))
			gomega.Expect(watching).ToNot(gomega.HaveKey("item-old"))
		})
	})
})

var _ = ginkgo.Describe("subject routing", func() {
	ginkgo.DescribeTable("subjectSessionID resolves the card's subject",
		func(item BoardItem, want string) {
			gomega.Expect(subjectSessionID(item)).To(gomega.Equal(want))
		},
		ginkgo.Entry("owner ref names the subject", BoardItem{ProducerID: "manager", LivenessRef: "owner:worker"}, "worker"),
		ginkgo.Entry("session ref names the subject", BoardItem{ProducerID: "manager", LivenessRef: "session:worker"}, "worker"),
		ginkgo.Entry("heartbeat ref names the subject from its basename", BoardItem{ProducerID: "manager", LivenessRef: "heartbeat:/state/worker"}, "worker"),
		ginkgo.Entry("no ref falls back to the producer", BoardItem{ProducerID: "worker"}, "worker"),
		ginkgo.Entry("an unparseable ref falls back to the producer", BoardItem{ProducerID: "worker", LivenessRef: "garbage"}, "worker"),
		ginkgo.Entry("an empty owner id falls back to the producer", BoardItem{ProducerID: "worker", LivenessRef: "owner:"}, "worker"),
		ginkgo.Entry("a session-prefixed producer is stripped", BoardItem{ProducerID: "session:worker"}, "worker"),
	)

	ginkgo.It("routes a relayed card's answer to its subject, not its producer", func() {
		worker := parkedSession("headless")
		worker.ID = "worker"
		manager := parkedSession("")
		manager.ID = "manager"
		supervisor := &boardSupervisor{sessions: []Session{*manager, *worker}}
		delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

		item := permissionItem("")
		item.ProducerID = "manager"
		item.LivenessRef = "owner:worker"

		gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
		gomega.Expect(supervisor.answeredIDs).To(gomega.Equal([]string{"worker"}))
	})

	ginkgo.It("keeps producer routing for a card with no subject", func() {
		worker := parkedSession("headless")
		worker.ID = "worker"
		supervisor := &boardSupervisor{sessions: []Session{*worker}}
		delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

		item := permissionItem("")
		item.ProducerID = "worker"

		gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
		gomega.Expect(supervisor.answeredIDs).To(gomega.Equal([]string{"worker"}))
	})

	// A ref that parses but names a session the registry no longer holds resolves
	// to NO owner, never to a stale one: falling back to the producer here would
	// re-create the very defect this change fixes, delivering the worker's answer
	// to the relaying manager.
	ginkgo.It("does not fall back to the producer when the subject names no live session", func() {
		manager := parkedSession("")
		manager.ID = "manager"
		supervisor := &boardSupervisor{sessions: []Session{*manager}}
		delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

		item := permissionItem("")
		item.ProducerID = "manager"
		item.LivenessRef = "owner:worker"

		gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
		gomega.Expect(supervisor.answeredIDs).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("answer close", func() {
	ginkgo.Describe("settledCards", func() {
		park := &Question{
			RequestID:   "req-1",
			Kind:        AnswerKindPermission,
			ToolName:    "Bash",
			RequestedAt: time.Now(),
		}

		ginkgo.It("returns the one open permission card for the answered park", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
				{ItemID: "b", State: "answered", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.HaveLen(1))
			gomega.Expect(cards[0].ItemID).To(gomega.Equal("a"))
		})

		ginkgo.It("returns both when two open cards match the park", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
				{ItemID: "b", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.HaveLen(2))
		})

		// A worker can hold its own park plus a helper's unbound card: the card
		// that names the park's request id decides alone, so the pair is not read
		// as two cards matching the park.
		ginkgo.It("prefers the bound card over an unbound card for the same producer", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "bound", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
				{ItemID: "unbound", State: "open", AnswerMechanism: "permission", ProducerID: "s1", Payload: "Bash: ls -la", CreatedAt: time.Now().Format(time.RFC3339)},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.HaveLen(1))
			gomega.Expect(cards[0].ItemID).To(gomega.Equal("bound"))
		})

		ginkgo.It("ignores another producer's card", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "s2", RequestID: "req-1"},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.BeEmpty())
		})

		ginkgo.It("ignores a card that names a different request", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "other"},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.BeEmpty())
		})

		ginkgo.It("matches a relayed card by its subject, not its producer", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "manager", LivenessRef: "owner:s1", RequestID: "req-1"},
			}, "s1", park)
			gomega.Expect(cards).To(gomega.HaveLen(1))
			gomega.Expect(cards[0].ItemID).To(gomega.Equal("a"))
		})

		ginkgo.It("does not match a relayed card for the manager's own id", func() {
			cards := settledCards([]BoardItem{
				{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "manager", LivenessRef: "owner:s1", RequestID: "req-1"},
			}, "manager", park)
			gomega.Expect(cards).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("boardStore.Answer", func() {
		ginkgo.It("posts answered_by, resolved_by, decision and the settled request id", func() {
			var got map[string]string
			var path string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "req-1", "")).To(gomega.Succeed())
			gomega.Expect(path).To(gomega.Equal("/api/1.0/attention/item-1/answer"))
			gomega.Expect(got).To(gomega.Equal(map[string]string{
				"answered_by": "supervisor",
				"resolved_by": "mgr-1",
				"decision":    "allow",
				"request_id":  "req-1",
			}))
		})

		// A card class with no park behind it omits the field rather than sending
		// an empty string: the store's own "no gate recorded" state is the absent
		// key, and "" would read as a recorded value.
		ginkgo.It("omits request_id when no gate is named", func() {
			var got map[string]string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "", "")).To(gomega.Succeed())
			gomega.Expect(got).To(gomega.Equal(map[string]string{
				"answered_by": "supervisor",
				"resolved_by": "mgr-1",
				"decision":    "allow",
			}))
		})

		// The store refuses a body carrying both resolved_by and invocation_id unless
		// they name the same binding, so a claim release omits resolved_by.
		ginkgo.It("sends invocation_id instead of resolved_by when given", func() {
			var got map[string]string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "req-1", "inv-1")).To(gomega.Succeed())
			gomega.Expect(got).To(gomega.Equal(map[string]string{
				"answered_by":   "supervisor",
				"invocation_id": "inv-1",
				"decision":      "allow",
				"request_id":    "req-1",
			}))
			gomega.Expect(got).ToNot(gomega.HaveKey("resolved_by"))
		})

		ginkgo.It("treats an ALREADY_ANSWERED 409 as already closed", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"ALREADY_ANSWERED","message":"already answered"}}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "", "")).To(gomega.Succeed())
		})

		// The defect this pins: a claim-mismatch 409 was swallowed as "already terminal",
		// so closeSettledCard logged a false success and the card closed unanswered.
		ginkgo.It("returns a claim-mismatch error on a 409 whose reason is the live claim", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","details":{"reason":"answer resolver does not match the live claim"}}}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			err := store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "", "")
			gomega.Expect(err).ToNot(gomega.Succeed())
			var mismatch *claimMismatchError
			gomega.Expect(stderrors.As(err, &mismatch)).To(gomega.BeTrue())
		})

		ginkgo.It("fails on a 409 that is neither already-answered nor claim-mismatch", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","message":"something else"}}`))
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "", "")).ToNot(gomega.Succeed())
		})

		ginkgo.It("fails on a server error", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()

			store := NewBoardStore(server.URL, nil)
			gomega.Expect(store.Answer(context.Background(), "item-1", "supervisor", "mgr-1", "allow", "", "")).ToNot(gomega.Succeed())
		})
	})
})

var _ = ginkgo.Describe("boardStore", func() {
	ginkgo.It("RecordAttempt posts the carrier and outcome to the attempt route", func() {
		var got map[string]string
		var path, method string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			method = r.Method
			_ = json.NewDecoder(r.Body).Decode(&got)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		store := NewBoardStore(server.URL, nil)
		gomega.Expect(store.RecordAttempt(
			context.Background(), "item-1", "claude-wrapper:board:park-gone", "expired", "session-1",
			"park gone — owner holds no park",
		)).To(gomega.Succeed())

		gomega.Expect(method).To(gomega.Equal(http.MethodPost))
		gomega.Expect(path).To(gomega.Equal("/api/1.0/attention/item-1/attempt"))
		gomega.Expect(got).To(gomega.Equal(map[string]string{
			"carrier":        "claude-wrapper:board:park-gone",
			"outcome":        "expired",
			"target_session": "session-1",
			"reason":         "park gone — owner holds no park",
		}))
	})

	// The guard is a silent no-op if the single-item read omits request_id, so the
	// decode is pinned against the wire shape the store sends.
	ginkgo.It("Get decodes request_id from the single-item read", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"item_id":"item-1","state":"answered","request_id":"req-1"}`))
		}))
		defer server.Close()

		store := NewBoardStore(server.URL, nil)
		item, err := store.Get(context.Background(), "item-1")

		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(item.RequestID).To(gomega.Equal("req-1"))
	})
})

var _ = ginkgo.Describe("closeSettledCard", func() {
	// settledPark is the park the answer settles: the current one, so a legacy
	// card raised for it is not stale.
	settledPark := func() *Question {
		return &Question{
			RequestID:   "req-1",
			Kind:        AnswerKindPermission,
			ToolName:    "Bash",
			RequestedAt: time.Now(),
		}
	}
	// freshCard is a legacy hook card — no request id — raised for settledPark.
	freshCard := func(itemID string) BoardItem {
		return BoardItem{
			ItemID:          itemID,
			State:           "open",
			AnswerMechanism: "permission",
			ProducerID:      "s1",
			Payload:         "Bash: ls -la",
			CreatedAt:       time.Now().Format(time.RFC3339),
		}
	}

	ginkgo.It("closes the card that names the answered request id", func() {
		store := &fakeBoardStore{items: []BoardItem{
			{
				ItemID: "a", State: "open", AnswerMechanism: "permission",
				ProducerID: "s1", RequestID: "req-1",
			},
		}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.Equal([]string{"a=supervisor:allow"}))
		gomega.Expect(store.answerRequestIDs).To(gomega.Equal([]string{"req-1"}))
	})

	// The two-open-park case: the worker's own bound card plus its helper's
	// unbound card. The bound card is the park's card; the helper's must stay open.
	ginkgo.It("closes the bound card and leaves the helper's unbound card open", func() {
		store := &fakeBoardStore{items: []BoardItem{
			{ItemID: "bound", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
			freshCard("helper"),
		}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.Equal([]string{"bound=supervisor:allow"}))
	})

	// The answer reached the worker through the wrapper's in-memory park before
	// the card close, so the card's answer is delivered. Without this attempt the
	// store holds the card open (open + answered_at) until the delivery bound,
	// and the worker's next park then matches two open cards.
	ginkgo.It("records a delivered attempt after closing so the store settles the held card", func() {
		store := &fakeBoardStore{items: []BoardItem{
			{ItemID: "a", State: "open", AnswerMechanism: "permission", ProducerID: "s1", RequestID: "req-1"},
		}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.attempts).To(gomega.Equal([]string{"a=delivered"}))
		gomega.Expect(store.carriers).To(gomega.Equal([]string{answerDeliveredCarrier}))
	})

	// SC2 — the defect this task exists to fix. The producer holds ONE open
	// operator-tier card, and a benign answer for a DIFFERENT request arrives. A
	// close keyed on the producer alone stamped that card answered; it must stay
	// open. The single-card fixture is what discriminates: with two open cards the
	// pre-change code already skipped, so a two-card fixture would pass untouched.
	ginkgo.It("leaves an operator-tier card open when a different request is answered", func() {
		store := &fakeBoardStore{items: []BoardItem{
			{
				ItemID: "operator-card", State: "open", AnswerMechanism: "permission",
				ProducerID: "s1", RequestID: "operator-req",
			},
		}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	// The live shape: the hook's permission card carries no request id, so the join
	// is the park it was raised for. A card that predates this park belongs to an
	// earlier gate and must not be stamped by this answer.
	ginkgo.It("leaves a stale card open even when it names the same tool", func() {
		stale := freshCard("old")
		stale.CreatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
		store := &fakeBoardStore{items: []BoardItem{stale}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	ginkgo.It("leaves a card open when it names a different tool", func() {
		card := freshCard("write-card")
		card.Payload = "Write: /etc/hosts"
		store := &fakeBoardStore{items: []BoardItem{card}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	ginkgo.It("closes a fresh legacy card raised for this park", func() {
		store := &fakeBoardStore{items: []BoardItem{freshCard("a")}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.Equal([]string{"a=supervisor:allow"}))
	})

	ginkgo.It("closes nothing when two cards match the park", func() {
		first := freshCard("a")
		second := freshCard("b")
		store := &fakeBoardStore{items: []BoardItem{first, second}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing when the board is not wired", func() {
		server := &RosterToolServer{}
		gomega.Expect(func() {
			server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")
		}).ToNot(gomega.Panic())
	})

	ginkgo.It("does nothing when the answer settles no park", func() {
		store := &fakeBoardStore{items: []BoardItem{freshCard("a")}}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", nil, "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing when the store cannot be read", func() {
		store := &fakeBoardStore{openErr: stderrors.New("store down")}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.BeEmpty())
	})

	ginkgo.It("swallows an answer error without panicking", func() {
		store := &fakeBoardStore{
			items:     []BoardItem{freshCard("a")},
			answerErr: stderrors.New("store rejected"),
		}
		server := &RosterToolServer{Board: store}

		gomega.Expect(func() {
			server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")
		}).ToNot(gomega.Panic())
	})

	// The defect this task pins: the store refused the answer with a claim-mismatch
	// 409, boardStore.Answer swallowed it as success, and the card closed unanswered.
	// The fix re-reads the item and reposts ONCE naming its invocation_id.
	ginkgo.It("retries once with the item's invocation_id after a claim-mismatch 409", func() {
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CanRelease: true, InvocationID: "inv-1",
		}
		store := &fakeBoardStore{
			items:      []BoardItem{card},
			answerErrs: []error{&claimMismatchError{}, nil},
		}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.Equal([]string{
			"a=supervisor:allow",
			"a=supervisor:allow",
		}))
		gomega.Expect(store.answerInvocationIDs).To(gomega.Equal([]string{"", "inv-1"}))
	})

	// A second refusal is reported, not looped: exactly two attempts, never a third.
	ginkgo.It("does not loop when the claim retry is also refused", func() {
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CanRelease: true, InvocationID: "inv-1",
		}
		store := &fakeBoardStore{
			items:      []BoardItem{card},
			answerErrs: []error{&claimMismatchError{}, &claimMismatchError{}},
		}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.HaveLen(2))
	})

	// A refusal that is not the claim-mismatch is not retried at all.
	ginkgo.It("does not retry an answer error that is not a claim mismatch", func() {
		store := &fakeBoardStore{
			items:      []BoardItem{freshCard("a")},
			answerErrs: []error{stderrors.New("store rejected")},
		}
		server := &RosterToolServer{Board: store}

		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(store.answers).To(gomega.HaveLen(1))
	})

	// End-to-end through the real boardStore: the store answers the first POST with a
	// claim-mismatch 409 and accepts the repost carrying the item's invocation_id. On
	// the pre-fix code boardStore.Answer swallowed that 409 as success, so only one
	// POST was made and the answer record never landed.
	ginkgo.It("re-reads the item and reposts with its invocation_id after a claim-mismatch 409", func() {
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CanRelease: true, InvocationID: "inv-1",
		}
		// A second open card with a different request_id: the fixture must prove the
		// answer targets the card this park settled, not "the first open item".
		other := BoardItem{
			ItemID: "b", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-other",
			CanRelease: true, InvocationID: "inv-2",
		}
		var posts []map[string]string
		var paths []string
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{other, card})
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/a":
				_ = json.NewEncoder(w).Encode(card)
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				posts = append(posts, body)
				paths = append(paths, r.URL.Path)
				if len(posts) == 1 {
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","details":{"reason":"answer resolver does not match the live claim"}}}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		defer storeServer.Close()

		server := &RosterToolServer{Board: NewBoardStore(storeServer.URL, nil)}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.HaveLen(2))
		gomega.Expect(paths).To(gomega.Equal([]string{
			"/api/1.0/attention/a/answer",
			"/api/1.0/attention/a/answer",
		}))
		gomega.Expect(posts[0]).To(gomega.HaveKeyWithValue("resolved_by", "mgr-1"))
		gomega.Expect(posts[1]).To(gomega.HaveKeyWithValue("invocation_id", "inv-1"))
		gomega.Expect(posts[1]).ToNot(gomega.HaveKey("resolved_by"))
	})

	// The defect this task fixes: a manager-tier permission card answered inside its
	// 120 s grace window got a MANAGER_TIER_ANSWER_GRACE 409 and the answer was
	// dropped. The close waits out the remaining window and reposts ONCE, landing the
	// answer record. The fake clock proves the wait covers the remaining grace time —
	// a no-wait retry would post at card age 100 s, still inside the window.
	ginkgo.It("waits out the manager-tier grace window and retries the answer once", func() {
		base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(base.Add(100 * time.Second)))
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CreatedAt: base.Format(time.RFC3339),
		}
		var callTimes []time.Time
		var posts []map[string]string
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{card})
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				posts = append(posts, body)
				callTimes = append(callTimes, clock.Now().Time())
				if len(posts) == 1 {
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"MANAGER_TIER_ANSWER_GRACE","message":"answer failed: manager-tier answer inside the grace window","details":{"item_id":"a"}}}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		defer storeServer.Close()

		var waits []time.Duration
		server := &RosterToolServer{
			Board: NewBoardStore(storeServer.URL, nil),
			Now:   clock,
			Sleep: func(ctx context.Context, d time.Duration) bool {
				waits = append(waits, d)
				clock.SetNow(clock.Now().Add(libtime.Duration(d)))
				return true
			},
		}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.HaveLen(2))
		gomega.Expect(waits).To(gomega.HaveLen(1))
		// The card was 100 s old at the answer, so 20 s of the 120 s window remained.
		gomega.Expect(waits[0]).To(gomega.BeNumerically(">=", 20*time.Second))
		gomega.Expect(callTimes[1].Sub(callTimes[0]) >= 20*time.Second).To(gomega.BeTrue())
		gomega.Expect(callTimes[1].After(base.Add(120*time.Second)) || callTimes[1].Equal(base.Add(120*time.Second))).To(gomega.BeTrue())
		gomega.Expect(posts[1]).To(gomega.HaveKeyWithValue("resolved_by", "mgr-1"))
		gomega.Expect(posts[1]).To(gomega.HaveKeyWithValue("decision", "allow"))
	})

	// A store that keeps refusing past the retry budget is reported with a WARNING and
	// never a success log, and the close does not loop: exactly one retry.
	ginkgo.It("logs a WARNING and does not loop when the grace-window retry is refused again", func() {
		base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(base.Add(100 * time.Second)))
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CreatedAt: base.Format(time.RFC3339),
		}
		posts := 0
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{card})
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				posts++
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"MANAGER_TIER_ANSWER_GRACE","message":"answer failed: manager-tier answer inside the grace window","details":{"item_id":"a"}}}`))
			}
		}))
		defer storeServer.Close()

		var logs bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&logs)
		defer log.SetOutput(previous)

		server := &RosterToolServer{
			Board: NewBoardStore(storeServer.URL, nil),
			Now:   clock,
			Sleep: func(ctx context.Context, d time.Duration) bool {
				clock.SetNow(clock.Now().Add(libtime.Duration(d)))
				return true
			},
		}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.Equal(2))
		gomega.Expect(logs.String()).To(gomega.ContainSubstring("WARNING: attention card \"a\" close failed after grace-window retry"))
		gomega.Expect(logs.String()).ToNot(gomega.ContainSubstring("closed by answer_permission"))
	})

	// A cancelled context ends the grace wait without a retry: the close stays bounded.
	ginkgo.It("does not retry when the grace wait is cancelled", func() {
		base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(base.Add(100 * time.Second)))
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CreatedAt: base.Format(time.RFC3339),
		}
		posts := 0
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{card})
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				posts++
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"MANAGER_TIER_ANSWER_GRACE","message":"answer failed: manager-tier answer inside the grace window","details":{"item_id":"a"}}}`))
			}
		}))
		defer storeServer.Close()

		var logs bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&logs)
		defer log.SetOutput(previous)

		server := &RosterToolServer{
			Board: NewBoardStore(storeServer.URL, nil),
			Now:   clock,
			Sleep: func(ctx context.Context, d time.Duration) bool { return false },
		}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.Equal(1))
		gomega.Expect(logs.String()).To(gomega.ContainSubstring("WARNING: attention card \"a\" close failed: grace window wait cancelled"))
		gomega.Expect(logs.String()).ToNot(gomega.ContainSubstring("closed by answer_permission"))
	})

	// The live sequence measured 2026-12-15: the first POST got a claim-mismatch 409
	// (a claim held the card), and the claim-retry POST carrying the item's
	// invocation_id got MANAGER_TIER_ANSWER_GRACE because the claim landed inside the
	// 120 s grace window. The grace wait must apply to the claim retry too, or the
	// answer is dropped exactly as before.
	ginkgo.It("waits out the grace window when the claim retry hits MANAGER_TIER_ANSWER_GRACE", func() {
		base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(base.Add(100 * time.Second)))
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CreatedAt:  base.Format(time.RFC3339),
			CanRelease: true, InvocationID: "inv-1",
		}
		var callTimes []time.Time
		var posts []map[string]string
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{card})
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/a":
				_ = json.NewEncoder(w).Encode(card)
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				posts = append(posts, body)
				callTimes = append(callTimes, clock.Now().Time())
				switch len(posts) {
				case 1:
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","details":{"reason":"answer resolver does not match the live claim"}}}`))
				case 2:
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"MANAGER_TIER_ANSWER_GRACE","message":"answer failed: manager-tier answer inside the grace window","details":{"item_id":"a"}}}`))
				default:
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{}`))
				}
			}
		}))
		defer storeServer.Close()

		var waits []time.Duration
		server := &RosterToolServer{
			Board: NewBoardStore(storeServer.URL, nil),
			Now:   clock,
			Sleep: func(ctx context.Context, d time.Duration) bool {
				waits = append(waits, d)
				clock.SetNow(clock.Now().Add(libtime.Duration(d)))
				return true
			},
		}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.HaveLen(3))
		gomega.Expect(posts[0]).To(gomega.HaveKeyWithValue("resolved_by", "mgr-1"))
		gomega.Expect(posts[1]).To(gomega.HaveKeyWithValue("invocation_id", "inv-1"))
		gomega.Expect(posts[2]).To(gomega.HaveKeyWithValue("invocation_id", "inv-1"))
		gomega.Expect(posts[2]).ToNot(gomega.HaveKey("resolved_by"))
		gomega.Expect(waits).To(gomega.HaveLen(1))
		gomega.Expect(waits[0]).To(gomega.BeNumerically(">=", 20*time.Second))
		gomega.Expect(callTimes[2].Sub(callTimes[1]) >= 20*time.Second).To(gomega.BeTrue())
		gomega.Expect(callTimes[2].After(base.Add(120*time.Second)) || callTimes[2].Equal(base.Add(120*time.Second))).To(gomega.BeTrue())
	})

	// The live sequence measured 2026-12-15 on v0.504.1: the worker resumed on the
	// in-memory answer and released the hook's claim while the grace window ran, so
	// the grace retry carrying the old invocation_id was refused claim-mismatch. The
	// retry must re-read the item and use the resolver it carries now — the session
	// resolver once the claim is gone.
	ginkgo.It("re-reads the item after the grace wait and reposts with the session resolver when the claim was released", func() {
		base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(base.Add(100 * time.Second)))
		card := BoardItem{
			ItemID: "a", State: "open", AnswerMechanism: "permission",
			ProducerID: "s1", RequestID: "req-1",
			CreatedAt:  base.Format(time.RFC3339),
			CanRelease: true, InvocationID: "inv-1",
		}
		released := card
		released.CanRelease = false
		released.InvocationID = ""
		var posts []map[string]string
		getItemCalls := 0
		storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
				_ = json.NewEncoder(w).Encode([]BoardItem{card})
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/a":
				getItemCalls++
				if getItemCalls == 1 {
					_ = json.NewEncoder(w).Encode(card)
					return
				}
				_ = json.NewEncoder(w).Encode(released)
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				posts = append(posts, body)
				switch len(posts) {
				case 1:
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR","details":{"reason":"answer resolver does not match the live claim"}}}`))
				case 2:
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":{"code":"MANAGER_TIER_ANSWER_GRACE","message":"answer failed: manager-tier answer inside the grace window","details":{"item_id":"a"}}}`))
				default:
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{}`))
				}
			}
		}))
		defer storeServer.Close()

		server := &RosterToolServer{
			Board: NewBoardStore(storeServer.URL, nil),
			Now:   clock,
			Sleep: func(ctx context.Context, d time.Duration) bool {
				clock.SetNow(clock.Now().Add(libtime.Duration(d)))
				return true
			},
		}
		server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")

		gomega.Expect(posts).To(gomega.HaveLen(3))
		gomega.Expect(posts[1]).To(gomega.HaveKeyWithValue("invocation_id", "inv-1"))
		gomega.Expect(posts[2]).To(gomega.HaveKeyWithValue("resolved_by", "mgr-1"))
		gomega.Expect(posts[2]).ToNot(gomega.HaveKey("invocation_id"))
	})

	// Only MANAGER_TIER_ANSWER_GRACE gets the time-bounded retry. A 404 and an
	// ALREADY_ANSWERED 409 are terminal: one store call, no second attempt.
	ginkgo.It("does not retry a 404 or an ALREADY_ANSWERED 409", func() {
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{name: "404", status: http.StatusNotFound, body: `{"error":{"code":"NOT_FOUND"}}`},
			{name: "ALREADY_ANSWERED", status: http.StatusConflict, body: `{"error":{"code":"ALREADY_ANSWERED","message":"already answered"}}`},
		} {
			card := BoardItem{
				ItemID: "a", State: "open", AnswerMechanism: "permission",
				ProducerID: "s1", RequestID: "req-1",
				CreatedAt: time.Now().Format(time.RFC3339),
			}
			posts := 0
			storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
					_ = json.NewEncoder(w).Encode([]BoardItem{card})
				case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/a/answer":
					posts++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			server := &RosterToolServer{
				Board: NewBoardStore(storeServer.URL, nil),
				Sleep: func(ctx context.Context, d time.Duration) bool {
					return false
				},
			}
			server.closeSettledCard(context.Background(), "s1", settledPark(), "allow", "mgr-1")
			storeServer.Close()

			gomega.Expect(posts).To(gomega.Equal(1), tc.name)
		}
	})
})

// A real record from the attention store, captured 2026-12-01 from
// GET /api/1.0/attention/53cb2dcda9ef86891582cb68e0a3a1e9.
//
// This spec exists because every other delivery spec builds BoardItem by hand,
// so none of them exercises the `json:"liveness_ref"` decode. That decode is the
// only link between the store and the routing decision — a wrong tag or a
// dropped field would leave every hand-built spec green while relayed answers
// kept routing to the relaying manager.
var _ = ginkgo.Describe("a relayed store record", func() {
	ginkgo.It("decodes liveness_ref and routes the answer to the subject, not the producer", func() {
		raw, readErr := os.ReadFile("testdata/board-item-relay.json")
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())

		var item BoardItem
		gomega.Expect(json.Unmarshal(raw, &item)).To(gomega.Succeed())

		const subjectID = "c04f622a-0a75-4c19-a027-f745a1733a7b"
		const producerID = "a360843f-abbd-4ba0-9eba-3c7f7d010fe1"
		gomega.Expect(item.ProducerID).To(gomega.Equal(producerID))
		gomega.Expect(item.LivenessRef).To(gomega.Equal("owner:" + subjectID))

		createdAt, parseErr := time.Parse(time.RFC3339, item.CreatedAt)
		gomega.Expect(parseErr).NotTo(gomega.HaveOccurred())

		// The stored record is a `message` card from a past park. Drive the
		// permission arm so the spec reaches the routing decision, date the park
		// before the card so the freshness guard does not refuse it, and name the
		// park's gate: the record predates the request-id stamping, and an unbound
		// permission card must prove its call — which a message payload cannot.
		item.AnswerMechanism = "permission"
		item.Decision = "allow"
		item.ResolvedBy = "operator"
		item.RequestID = "req-relay"

		subject := &Session{
			ID:   subjectID,
			Cwd:  "/tmp",
			Mode: "headless",
			Question: &Question{
				RequestID:   "req-relay",
				ToolName:    "Bash",
				Kind:        AnswerKindPermission,
				RequestedAt: createdAt.Add(-time.Minute),
			},
		}
		supervisor := &boardSupervisor{sessions: []Session{*subject}}
		delivery := &BoardDelivery{Supervisor: supervisor, Store: &fakeBoardStore{}}

		gomega.Expect(delivery.deliver(context.Background(), item, "permission")).To(gomega.Succeed())
		gomega.Expect(supervisor.answeredIDs).To(gomega.Equal([]string{subjectID}))
	})
})
