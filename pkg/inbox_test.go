// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// inboxFixture is one supervisor holding one child whose stdin is a recorder, so
// a spec can assert exactly which turns were written and when.
type inboxFixture struct {
	sup    *supervisor
	child  *child
	writer *recordWriter
	clock  libtime.CurrentDateTime
	locks  *SessionLocks
	store  SessionStore
	seq    int
}

const inboxSessionID = "sid-inbox"

// newInboxFixture builds an idle child. role decides whether the turn-end path
// would stop it: a manager is never stopped at turn end, so a spec that lets
// apply start its goroutines uses one and never reaches a kill of the fixture's
// pid — which is zero, and signalling pid 0 would take the test binary down.
func newInboxFixture(ctx context.Context, role string) *inboxFixture {
	clock := libtime.NewCurrentDateTime()
	clock.SetNow(libtime.DateTime(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)))
	dir := ginkgo.GinkgoT().TempDir()
	store := NewSessionStore(filepath.Join(dir, "sessions"))
	gomega.Expect(os.MkdirAll(store.Dir(inboxSessionID), 0o700)).To(gomega.Succeed())
	gomega.Expect(store.Save(ctx, SessionRecord{ID: inboxSessionID})).To(gomega.Succeed())
	locks := NewSessionLocks()
	writer := &recordWriter{}
	c := &child{
		id:          inboxSessionID,
		now:         clock,
		stdin:       writer,
		subscribers: map[int]chan Event{},
		ctx:         ctx,
		session: Session{
			ID:    inboxSessionID,
			State: StateIdle,
			Mode:  SpawnModeHeadless,
			Role:  role,
		},
	}
	sup := &supervisor{
		ctx:      ctx,
		now:      clock,
		store:    store,
		sessions: map[string]*child{inboxSessionID: c},
		pending:  NewPending(),
		locks:    locks,
	}
	sup.wireInbox(c, nil)
	// The event loop persists off-thread, and the record lives in the spec's temp
	// directory: wait for those writes before ginkgo removes it.
	ginkgo.DeferCleanup(c.inbox.background.Wait)
	return &inboxFixture{sup: sup, child: c, writer: writer, clock: clock, locks: locks, store: store}
}

// startTurn writes a turn the way the message route does, leaving the child busy.
func (f *inboxFixture) startTurn(ctx context.Context) {
	gomega.Expect(f.child.send(ctx, "work")).To(gomega.Succeed())
}

// closeTurn feeds the child's own `result` event through the event loop.
func (f *inboxFixture) closeTurn() {
	f.seq++
	f.child.apply(f.seq, map[string]any{"type": "result", "subtype": "success"}, false)
}

// state reads one item's current state through the public read.
func (f *inboxFixture) state(ctx context.Context, id string) InboxItemState {
	items, err := f.sup.Inbox(ctx, inboxSessionID)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, item := range items {
		if item.ID == id {
			return item.State
		}
	}
	return ""
}

// item reads one item through the public read.
func (f *inboxFixture) item(ctx context.Context, id string) InboxItem {
	items, err := f.sup.Inbox(ctx, inboxSessionID)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	return InboxItem{}
}

// persisted reads the inbox the durable record carries.
func (f *inboxFixture) persisted(ctx context.Context) []InboxItem {
	record, err := f.store.Load(ctx, inboxSessionID)
	if err != nil {
		return nil
	}
	return record.Inbox
}

func (f *inboxFixture) written() []string {
	f.writer.mutex.Lock()
	defer f.writer.mutex.Unlock()
	return append([]string{}, f.writer.writes...)
}

func (f *inboxFixture) enqueue(ctx context.Context, text string) InboxItem {
	item, deduplicated, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: text})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(deduplicated).To(gomega.BeFalse())
	return item
}

var _ = ginkgo.Describe("inbox item types", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("validates every available kind and state and refuses an unknown one", func() {
		for _, kind := range AvailableInboxItemKinds {
			gomega.Expect(kind.Validate(ctx)).To(gomega.Succeed())
		}
		for _, state := range AvailableInboxItemStates {
			gomega.Expect(state.Validate(ctx)).To(gomega.Succeed())
		}
		gomega.Expect(InboxItemKind("macro").Validate(ctx)).To(gomega.HaveOccurred())
		gomega.Expect(InboxItemState("lost").Validate(ctx)).To(gomega.HaveOccurred())
		gomega.Expect(AvailableInboxItemStates).To(gomega.HaveLen(6))
		gomega.Expect(SlashCommandInboxItemKind.String()).To(gomega.Equal("slash-command"))
		gomega.Expect(SessionEndedInboxItemState.String()).To(gomega.Equal("session-ended"))
	})

	// The time of a request is taken before the lock that decides the order.
	ginkgo.DescribeTable("orders accepted_at like the queue",
		func(offset time.Duration, expected time.Duration) {
			first := libtime.DateTime(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC))
			var items []InboxItem
			for _, now := range []libtime.DateTime{first, first.Add(libtime.Duration(offset))} {
				item, err := newInboxItem(ctx, InboxRequest{Text: "hello"}, now)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				var stored InboxItem
				items, stored, _, err = acceptInboxItem(ctx, "session", items, item)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(stored).To(gomega.Equal(items[len(items)-1]))
			}
			gomega.Expect(items).To(gomega.HaveLen(2))
			gomega.Expect(items[1].AcceptedAt).To(gomega.Equal(first.Add(libtime.Duration(expected))))
		},
		ginkgo.Entry("later", time.Second, time.Second),
		ginkgo.Entry("the same time", time.Duration(0), time.Microsecond),
		ginkgo.Entry("earlier", -2*time.Microsecond, time.Microsecond),
	)

	ginkgo.It("renders an item with snake_case fields and omits the unset ones", func() {
		now := libtime.DateTime(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
		item, err := newInboxItem(ctx, InboxRequest{Text: "hello"}, now)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		encoded, err := marshalJSON(ctx, item)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(encoded).To(gomega.ContainSubstring(`"kind":"message"`))
		gomega.Expect(encoded).To(gomega.ContainSubstring(`"state":"accepted"`))
		gomega.Expect(encoded).To(gomega.ContainSubstring(`"accepted_at":"2026-12-08T10:00:00Z"`))
		// The default expiry is sixty minutes.
		gomega.Expect(encoded).To(gomega.ContainSubstring(`"expires_at":"2026-12-08T11:00:00Z"`))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("delivered_at"))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("closed_at"))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("reason"))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("write_started_at"))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("submitted_at"))
		gomega.Expect(encoded).NotTo(gomega.ContainSubstring("transcript_offset"))
	})

	// Retention must never cost an item that is still owed something: only the
	// oldest settled items go.
	ginkgo.It("keeps the 50 most recent terminal items and every non-terminal one", func() {
		items := make([]InboxItem, 0, 62)
		items = append(items, InboxItem{ID: "pending-old", State: AcceptedInboxItemState})
		for index := 0; index < 60; index++ {
			items = append(items, InboxItem{ID: "ran-" + string(rune('A'+index)), State: RanInboxItemState})
		}
		items = append(items, InboxItem{ID: "delivered-new", State: DeliveredInboxItemState})

		kept := trimInboxItems(items)

		gomega.Expect(kept).To(gomega.HaveLen(52))
		gomega.Expect(kept[0].ID).To(gomega.Equal("pending-old"))
		// The ten oldest terminal items are the ones dropped.
		gomega.Expect(kept[1].ID).To(gomega.Equal("ran-" + string(rune('A'+10))))
		gomega.Expect(kept[51].ID).To(gomega.Equal("delivered-new"))
	})
})

var _ = ginkgo.Describe("supervisor inbox", func() {
	var (
		ctx context.Context
		f   *inboxFixture
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		f = newInboxFixture(ctx, RoleManager)
	})

	ginkgo.It("accepts an item for a busy child and writes nothing", func() {
		f.startTurn(ctx)

		item := f.enqueue(ctx, "Reply with PROBE.")

		gomega.Expect(item.State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(item.Kind).To(gomega.Equal(MessageInboxItemKind))
		gomega.Expect(f.written()).To(gomega.HaveLen(1), "only the running turn itself was written")
		gomega.Consistently(f.writer.count, "50ms").Should(gomega.Equal(1))
	})

	ginkgo.It("writes the item once at the result that closes the running turn, then marks it ran", func() {
		f.startTurn(ctx)
		item := f.enqueue(ctx, "Reply with PROBE.")

		f.closeTurn()

		gomega.Eventually(func() InboxItemState { return f.state(ctx, item.ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(2))
		gomega.Expect(f.written()[1]).To(gomega.ContainSubstring("Reply with PROBE."))
		gomega.Expect(f.item(ctx, item.ID).DeliveredAt).NotTo(gomega.BeNil())

		f.closeTurn()

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(RanInboxItemState))
		gomega.Expect(f.item(ctx, item.ID).ClosedAt).NotTo(gomega.BeNil())
		gomega.Consistently(f.writer.count, "50ms").Should(gomega.Equal(2), "the item is written exactly once")
	})

	ginkgo.It("delivers at once to an idle child", func() {
		item := f.enqueue(ctx, "Reply with PROBE.")

		gomega.Expect(item.State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(1))
		gomega.Expect(f.written()[0]).To(gomega.ContainSubstring("Reply with PROBE."))
		gomega.Expect(f.child.snapshot().PendingTurns).To(gomega.Equal(1))
	})

	ginkgo.It("delivers two items one per turn boundary, in order", func() {
		f.startTurn(ctx)
		first := f.enqueue(ctx, "first message")
		second := f.enqueue(ctx, "second message")

		f.closeTurn()
		gomega.Eventually(func() InboxItemState { return f.state(ctx, first.ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.state(ctx, second.ID)).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Consistently(f.writer.count, "50ms").Should(gomega.Equal(2))

		f.closeTurn()
		gomega.Eventually(func() InboxItemState { return f.state(ctx, second.ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.state(ctx, first.ID)).To(gomega.Equal(RanInboxItemState))

		written := f.written()
		gomega.Expect(written).To(gomega.HaveLen(3))
		gomega.Expect(written[1]).To(gomega.ContainSubstring("first message"))
		gomega.Expect(written[2]).To(gomega.ContainSubstring("second message"))
	})

	ginkgo.It("collapses the same slash command queued twice while busy", func() {
		f.startTurn(ctx)
		first := f.enqueue(ctx, "/reload-plugins")

		again, deduplicated, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "/reload-plugins"})

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(again.ID).To(gomega.Equal(first.ID))
		items, err := f.sup.Inbox(ctx, inboxSessionID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(1))
		gomega.Expect(items[0].Kind).To(gomega.Equal(SlashCommandInboxItemKind))
	})

	ginkgo.It("keeps two different slash commands and never collapses a message", func() {
		f.startTurn(ctx)
		a := f.enqueue(ctx, "/mcp reconnect a")
		b := f.enqueue(ctx, "/mcp reconnect b")
		f.enqueue(ctx, "same words")
		f.enqueue(ctx, "same words")

		items, err := f.sup.Inbox(ctx, inboxSessionID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(4))
		gomega.Expect(a.ID).NotTo(gomega.Equal(b.ID))
	})

	ginkgo.It("refuses a slash command outside the allowlist and records nothing", func() {
		_, _, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "/exit"})

		gomega.Expect(stderrors.Is(err, ErrSlashCommandNotAllowed)).To(gomega.BeTrue())
		items, inboxErr := f.sup.Inbox(ctx, inboxSessionID)
		gomega.Expect(inboxErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.BeEmpty())
		gomega.Expect(f.written()).To(gomega.BeEmpty())
	})

	ginkgo.It("accepts every step of the compact macro", func() {
		for _, macro := range AvailableMacros() {
			if macro.Name != "compact" {
				continue
			}
			for _, step := range macro.Steps {
				gomega.Expect(f.enqueue(ctx, step).Kind).To(gomega.Equal(SlashCommandInboxItemKind), step)
			}
			return
		}
		ginkgo.Fail("no compact macro")
	})

	ginkgo.It("accepts a /goal condition, so a busy child's goal can be queued", func() {
		item := f.enqueue(ctx, "/goal every Success Criteria box is ticked")

		gomega.Expect(item.Kind).To(gomega.Equal(SlashCommandInboxItemKind))
		gomega.Expect(item.Text).To(gomega.Equal("/goal every Success Criteria box is ticked"))
	})

	ginkgo.DescribeTable("refuses a malformed /goal line and records nothing",
		func(text string) {
			_, _, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: text})

			gomega.Expect(stderrors.Is(err, ErrSlashCommandNotAllowed)).To(gomega.BeTrue())
			items, inboxErr := f.sup.Inbox(ctx, inboxSessionID)
			gomega.Expect(inboxErr).NotTo(gomega.HaveOccurred())
			gomega.Expect(items).To(gomega.BeEmpty())
		},
		ginkgo.Entry("no condition", "/goal"),
		ginkgo.Entry("only whitespace", "/goal   "),
		ginkgo.Entry("a second line", "/goal first\n/exit"),
		ginkgo.Entry("a carriage return", "/goal first\rsecond"),
		ginkgo.Entry("over the rune cap", "/goal "+strings.Repeat("x", MaxGoalConditionLength+1)),
	)

	ginkgo.It("refuses an empty text and a negative expiry", func() {
		_, _, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "  "})
		gomega.Expect(stderrors.Is(err, ErrInvalidInboxRequest)).To(gomega.BeTrue())

		_, _, err = f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "hello", ExpiresIn: -time.Second})
		gomega.Expect(stderrors.Is(err, ErrInvalidInboxRequest)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses an item once the child holds the maximum of unsettled items, and accepts again after one settles", func() {
		f.startTurn(ctx)
		for index := 0; index < InboxMaxPending; index++ {
			f.enqueue(ctx, fmt.Sprintf("message %d", index))
		}

		_, _, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "one too many"})

		gomega.Expect(stderrors.Is(err, ErrInboxFull)).To(gomega.BeTrue())
		items, inboxErr := f.sup.Inbox(ctx, inboxSessionID)
		gomega.Expect(inboxErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(InboxMaxPending))

		// The running turn closes: the oldest item is written, the turn it opened
		// closes, and that item is settled — so there is room for one more.
		f.closeTurn()
		gomega.Eventually(func() InboxItemState { return f.state(ctx, items[0].ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))
		f.closeTurn()
		gomega.Expect(f.state(ctx, items[0].ID)).To(gomega.Equal(RanInboxItemState))
		gomega.Eventually(func() InboxItemState { return f.state(ctx, items[1].ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))

		_, _, err = f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "room again"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("answers the existing sentinels for an unknown and an exited session", func() {
		_, _, err := f.sup.Enqueue(ctx, "nobody", InboxRequest{Text: "hello"})
		gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeTrue())
		_, err = f.sup.Inbox(ctx, "nobody")
		gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeTrue())

		f.child.reap(nil)
		_, _, err = f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{Text: "hello"})
		gomega.Expect(stderrors.Is(err, ErrSessionExited)).To(gomega.BeTrue())
	})

	ginkgo.It("expires an overdue accepted item on a sweep and never writes it", func() {
		f.startTurn(ctx)
		item, _, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{
			Text: "too late", ExpiresIn: time.Minute,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		f.sup.SweepInbox(ctx)
		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(AcceptedInboxItemState),
			"an item inside its window is left alone")

		f.clock.SetNow(f.clock.Now().Add(libtime.Duration(2 * time.Minute)))
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(ExpiredInboxItemState))
		gomega.Expect(f.item(ctx, item.ID).ClosedAt).NotTo(gomega.BeNil())
		// The turn boundary that follows must not resurrect it.
		f.closeTurn()
		gomega.Consistently(f.writer.count, "50ms").Should(gomega.Equal(1))
	})

	ginkgo.It("holds an item behind a parked question and delivers once it clears", func() {
		f.child.setQuestion(Question{RequestID: "req-1"})

		item := f.enqueue(ctx, "after the question")
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.written()).To(gomega.BeEmpty())

		f.child.clearQuestion("req-1", ObservedClosedByAnswer)
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(1))
	})

	ginkgo.It("holds an item behind a held session lock and delivers once it is released", func() {
		release, ok := f.locks.TryAcquire(inboxSessionID)
		gomega.Expect(ok).To(gomega.BeTrue())

		item := f.enqueue(ctx, "after the sequence")
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.written()).To(gomega.BeEmpty())

		release()
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(1))
		// The lock is held for the write only, so the next writer is not shut out.
		releaseAgain, free := f.locks.TryAcquire(inboxSessionID)
		gomega.Expect(free).To(gomega.BeTrue())
		releaseAgain()
	})

	ginkgo.It("puts an item back with the error when the write fails, and retries on a sweep", func() {
		f.child.stdin = failingWriter{}

		item := f.enqueue(ctx, "retry me")

		gomega.Expect(item.State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(item.Reason).To(gomega.ContainSubstring("write"))
		gomega.Expect(f.child.snapshot().PendingTurns).To(gomega.Equal(0))

		f.child.stdin = f.writer
		f.sup.SweepInbox(ctx)

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.item(ctx, item.ID).Reason).To(gomega.BeEmpty())
	})

	ginkgo.It("settles accepted and delivered-not-ran items as session-ended at reap", func() {
		delivered := f.enqueue(ctx, "delivered, never closed")
		accepted := f.enqueue(ctx, "never written")
		gomega.Expect(delivered.State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(accepted.State).To(gomega.Equal(AcceptedInboxItemState))

		f.child.reap(nil)

		gomega.Expect(f.state(ctx, accepted.ID)).To(gomega.Equal(SessionEndedInboxItemState))
		gomega.Expect(f.item(ctx, accepted.ID).Reason).To(gomega.BeEmpty())
		gomega.Expect(f.state(ctx, delivered.ID)).To(gomega.Equal(SessionEndedInboxItemState))
		gomega.Expect(f.item(ctx, delivered.ID).Reason).To(gomega.Equal(inboxReasonCloseUnobserved))
		gomega.Expect(f.item(ctx, delivered.ID).ClosedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("reports the inbox keep reason while an item is accepted, and stops once it is written", func() {
		f.child.setQuestion(Question{RequestID: "req-1"})
		f.enqueue(ctx, "/reload-plugins")
		f.child.clearQuestion("req-1", ObservedClosedByAnswer)

		f.child.mutex.Lock()
		reason, keep := f.child.keepReasonLocked()
		f.child.mutex.Unlock()
		gomega.Expect(keep).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(reasonInboxPending))

		f.sup.SweepInbox(ctx)
		f.closeTurn()

		f.child.mutex.Lock()
		_, keep = f.child.keepReasonLocked()
		f.child.mutex.Unlock()
		gomega.Expect(keep).To(gomega.BeFalse(), "a settled inbox no longer keeps the child")
	})

	// The reservation is what the turn-end close reads between "this item is next"
	// and the write's own pendingTurns++.
	ginkgo.It("reports the inbox keep reason while a delivery is reserved", func() {
		f.child.mutex.Lock()
		f.child.inbox.inFlight = true
		reason, keep := f.child.keepReasonLocked()
		f.child.mutex.Unlock()

		gomega.Expect(keep).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(reasonInboxPending))
	})

	ginkgo.It("persists the inbox after every transition", func() {
		f.startTurn(ctx)
		item := f.enqueue(ctx, "/reload-plugins")
		gomega.Expect(f.persisted(ctx)).To(gomega.HaveLen(1))
		gomega.Expect(f.persisted(ctx)[0].State).To(gomega.Equal(AcceptedInboxItemState))

		f.closeTurn()
		gomega.Eventually(func() InboxItemState {
			if persisted := f.persisted(ctx); len(persisted) == 1 {
				return persisted[0].State
			}
			return ""
		}, "2s").Should(gomega.Equal(DeliveredInboxItemState))

		f.closeTurn()
		gomega.Eventually(func() InboxItemState {
			if persisted := f.persisted(ctx); len(persisted) == 1 {
				return persisted[0].State
			}
			return ""
		}, "2s").Should(gomega.Equal(RanInboxItemState))
		gomega.Expect(f.persisted(ctx)[0].ID).To(gomega.Equal(item.ID))
	})

	ginkgo.It("persists the session-ended verdict at reap", func() {
		f.startTurn(ctx)
		f.enqueue(ctx, "never written")

		f.child.reap(nil)

		gomega.Eventually(func() InboxItemState {
			if persisted := f.persisted(ctx); len(persisted) == 1 {
				return persisted[0].State
			}
			return ""
		}, "2s").Should(gomega.Equal(SessionEndedInboxItemState))
	})

	ginkgo.It("restores an adopted child's items and does not invent a close", func() {
		accepted := InboxItem{ID: "acc", Kind: MessageInboxItemKind, Text: "pending",
			State: AcceptedInboxItemState, ExpiresAt: f.clock.Now().Add(libtime.Duration(time.Hour))}
		delivered := InboxItem{ID: "del", Kind: SlashCommandInboxItemKind, Text: "/compact",
			State: DeliveredInboxItemState, ExpiresAt: f.clock.Now().Add(libtime.Duration(time.Hour))}
		adopted := newInboxFixture(ctx, RoleManager)
		adopted.sup.wireInbox(adopted.child, []InboxItem{accepted, delivered})

		gomega.Expect(adopted.state(ctx, "acc")).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(adopted.state(ctx, "del")).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(adopted.item(ctx, "del").Reason).To(gomega.Equal(inboxReasonRestarted))

		// A result this daemon cannot attribute must not settle the restored item:
		// the successor's turn numbering starts over, so nothing ties it to that turn.
		adopted.closeTurn()
		gomega.Eventually(func() InboxItemState { return adopted.state(ctx, "acc") }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState), "the accepted item is delivered by the normal trigger")
		gomega.Expect(adopted.state(ctx, "del")).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("delivers a message carrying an answer id once, however often it is sent", func() {
		f.startTurn(ctx)
		first, deduplicated, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{
			Text:     "attention answer: the board",
			AnswerID: "answer-1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeFalse())
		gomega.Expect(first.AnswerID).To(gomega.Equal("answer-1"))

		// A redelivery of the same answer generation is the same decision, not a
		// second message: the inbox returns the existing item and writes nothing.
		second, deduplicated, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{
			Text:     "attention answer: the board",
			AnswerID: "answer-1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(second.ID).To(gomega.Equal(first.ID))
		gomega.Expect(f.written()).To(gomega.HaveLen(1), "only the running turn was written")

		f.closeTurn()
		gomega.Eventually(func() InboxItemState { return f.state(ctx, first.ID) }, "2s").
			Should(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(2))

		// After delivery it is still the same answer id: a late redelivery must not
		// write it again.
		third, deduplicated, err := f.sup.Enqueue(ctx, inboxSessionID, InboxRequest{
			Text:     "attention answer: the board",
			AnswerID: "answer-1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(third.ID).To(gomega.Equal(first.ID))
		gomega.Consistently(f.writer.count, "50ms").Should(gomega.Equal(2))
	})

	ginkgo.It("still treats a second message with no answer id as a second message", func() {
		f.startTurn(ctx)
		first := f.enqueue(ctx, "same text")
		second := f.enqueue(ctx, "same text")
		gomega.Expect(second.ID).NotTo(gomega.Equal(first.ID))
	})
})

var _ = ginkgo.Describe("inbox and the zero-turn retry", func() {
	var (
		ctx context.Context
		f   *inboxFixture
	)

	// A headless WORKER, because only a worker's turn end reaches the zero-turn
	// retry. Its ctx is nil so apply starts no turn-end goroutine: the retry is
	// called directly, and nothing ever signals the fixture's zero pid.
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		f = newInboxFixture(ctx, "")
		f.child.ctx = nil
	})

	syntheticAnswer := func() {
		f.seq++
		f.child.apply(f.seq, map[string]any{
			"type":    "assistant",
			"message": map[string]any{"model": syntheticModel},
		}, false)
	}

	ginkgo.It("does not re-send a slash-command item whose turn closed with zero assistant turns", func() {
		item := f.enqueue(ctx, "/reload-plugins")
		gomega.Expect(item.State).To(gomega.Equal(DeliveredInboxItemState))

		syntheticAnswer()
		f.closeTurn()

		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(RanInboxItemState))
		gomega.Expect(f.child.retryZeroTurn(ctx)).To(gomega.BeFalse())
		gomega.Expect(f.written()).To(gomega.HaveLen(1), "the command ran once and is not written again")
	})

	// The exemption is the slash item's alone: a message that produced nothing is
	// still a failed turn, and the retry still owns it.
	ginkgo.It("still re-sends a message item whose turn produced nothing", func() {
		f.enqueue(ctx, "Reply with PROBE.")

		f.closeTurn()

		gomega.Expect(f.child.retryZeroTurn(ctx)).To(gomega.BeTrue())
		gomega.Expect(f.written()).To(gomega.HaveLen(2))
		gomega.Expect(f.written()[1]).To(gomega.ContainSubstring("Reply with PROBE."))
	})

	// The re-send is decided on a goroutine apply starts after the inbox hook, so
	// the hook has to recognise the turn itself or both would write at once.
	ginkgo.It("leaves the boundary to a zero-turn re-send that is about to happen", func() {
		f.startTurn(ctx)
		item := f.enqueue(ctx, "after the retry")
		f.child.ctx = ctx
		f.child.procGone.Store(true)

		f.closeTurn()

		f.child.mutex.Lock()
		due := f.child.zeroTurnRetryDueLocked()
		reserved := f.child.inbox.inFlight
		f.child.mutex.Unlock()
		gomega.Expect(due).To(gomega.BeTrue())
		gomega.Expect(reserved).To(gomega.BeFalse())
		gomega.Expect(f.state(ctx, item.ID)).To(gomega.Equal(AcceptedInboxItemState))
	})
})

// The record is what a successor daemon has to go on, so this drives a REAL
// child across a supervisor hand-over: the item is accepted by one supervisor,
// read from disk by the next, and delivered and closed there.
var _ = ginkgo.Describe("inbox across a daemon restart", func() {
	ginkgo.It("restores an accepted item from the record and delivers it", func() {
		ctx := context.Background()
		dir := ginkgo.GinkgoT().TempDir()
		store := NewSessionStore(filepath.Join(dir, "sessions"))
		script := filepath.Join(dir, "echo-child.sh")
		gomega.Expect(os.WriteFile(script, []byte("#!/bin/sh\n"+
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n"+
			"while IFS= read -r line; do\n"+
			"  printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\"}'\n"+
			"done\n"), 0o700)).To(gomega.Succeed())
		newSupervisor := func(locks *SessionLocks) *supervisor {
			return &supervisor{
				ctx:       ctx,
				claudeBin: script,
				now:       libtime.NewCurrentDateTime(),
				selfURL:   "http://localhost:0",
				store:     store,
				sessions:  map[string]*child{},
				pending:   NewPending(),
				locks:     locks,
			}
		}
		childOf := func(s *supervisor, id string) *child {
			s.mutex.RLock()
			defer s.mutex.RUnlock()
			return s.sessions[id]
		}

		locks := NewSessionLocks()
		first := newSupervisor(locks)
		// A manager, so the turn-end path never stops the child under the spec.
		session, err := first.Spawn(ctx, SpawnOptions{Cwd: dir, Role: RoleManager})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() {
			c := childOf(first, session.ID)
			if c == nil || c.pid <= 0 {
				return
			}
			if killErr := syscall.Kill(-c.pid, syscall.SIGKILL); killErr != nil &&
				!stderrors.Is(killErr, syscall.ESRCH) {
				gomega.Expect(killErr).NotTo(gomega.HaveOccurred())
			}
		})
		gomega.Eventually(func() State {
			return childOf(first, session.ID).snapshot().State
		}, "5s").Should(gomega.Equal(StateIdle))

		// The held lock is what keeps the item accepted on an otherwise idle child.
		release, ok := locks.TryAcquire(session.ID)
		gomega.Expect(ok).To(gomega.BeTrue())
		item, _, err := first.Enqueue(ctx, session.ID, InboxRequest{Text: "/reload-plugins"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(item.State).To(gomega.Equal(AcceptedInboxItemState))
		release()

		record, err := store.Load(ctx, session.ID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(record.Inbox).To(gomega.HaveLen(1))
		gomega.Expect(record.Inbox[0].State).To(gomega.Equal(AcceptedInboxItemState))

		successor := newSupervisor(nil)
		report, err := successor.Adopt(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Adopted).To(gomega.ConsistOf(session.ID))
		// Registered after the kill above, so it runs first: the successor's
		// off-thread record writes finish before the child and the directory go.
		ginkgo.DeferCleanup(func() { childOf(successor, session.ID).inbox.background.Wait() })
		gomega.Eventually(func() State {
			return childOf(successor, session.ID).snapshot().State
		}, "5s").Should(gomega.Equal(StateIdle))

		restored, err := successor.Inbox(ctx, session.ID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(restored).To(gomega.HaveLen(1))
		gomega.Expect(restored[0].ID).To(gomega.Equal(item.ID))
		gomega.Expect(restored[0].State).To(gomega.Equal(AcceptedInboxItemState))

		successor.SweepInbox(ctx)

		gomega.Eventually(func() InboxItemState {
			items, inboxErr := successor.Inbox(ctx, session.ID)
			if inboxErr != nil || len(items) != 1 {
				return ""
			}
			return items[0].State
		}, "5s").Should(gomega.Equal(RanInboxItemState))
		gomega.Eventually(func() string {
			loaded, loadErr := store.Load(ctx, session.ID)
			if loadErr != nil || len(loaded.Inbox) != 1 {
				return ""
			}
			return strings.TrimSpace(loaded.Inbox[0].State.String())
		}, "5s").Should(gomega.Equal("ran"))
	})
})
