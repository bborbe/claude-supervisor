// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ObservedActivityFor", func() {
	ginkgo.DescribeTable("this process's state as the record's activity word",
		func(state State, want ObservedActivity) {
			gomega.Expect(ObservedActivityFor(state)).To(gomega.Equal(want))
		},
		ginkgo.Entry("starting", StateStarting, ObservedActivityStarting),
		ginkgo.Entry("generating is stored as busy", StateGenerating, ObservedActivityBusy),
		ginkgo.Entry("idle", StateIdle, ObservedActivityIdle),
		ginkgo.Entry("exited", StateExited, ObservedActivityExited),
		// An unknown state yields no activity rather than a guess, so the store
		// refuses the write instead of storing a wrong word as fact.
		ginkgo.Entry("an unknown state", State("nonsense"), ObservedActivity("")),
	)
})

var _ = ginkgo.Describe("ObservedRoleFor", func() {
	ginkgo.DescribeTable("this process's role word as the record's",
		func(role string, want string) {
			gomega.Expect(ObservedRoleFor(role)).To(gomega.Equal(want))
		},
		ginkgo.Entry("a manager stays a manager", "manager", "manager"),
		ginkgo.Entry("an agent is a worker", "agent", "worker"),
		ginkgo.Entry("a human is a worker", "human", "worker"),
		ginkgo.Entry("an unknown role is absent", "", ""),
	)
})

var _ = ginkgo.Describe("ObservedSessionTypeFor", func() {
	ginkgo.It("reports headless for a headless spawn", func() {
		gomega.Expect(ObservedSessionTypeFor("headless")).To(gomega.Equal("headless"))
	})

	ginkgo.It("reports tab for anything else", func() {
		gomega.Expect(ObservedSessionTypeFor("interactive")).To(gomega.Equal("tab"))
	})
})

var _ = ginkgo.Describe("buildObservedRecord", func() {
	ginkgo.It("carries the identity, task binding and activity", func() {
		session := Session{
			ID:    "abc",
			State: StateGenerating,
			Mode:  "headless",
			Role:  "agent",
		}

		record := buildObservedRecord(session, "Some Task", "private-personal")

		gomega.Expect(record.SessionID).To(gomega.Equal("abc"))
		gomega.Expect(record.Role).To(gomega.Equal("worker"))
		gomega.Expect(record.SessionType).To(gomega.Equal("headless"))
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
		gomega.Expect(record.Task).To(gomega.Equal("Some Task"))
		gomega.Expect(record.Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(record.Question).To(gomega.BeNil())
	})

	ginkgo.It("carries no question when the session is not parked", func() {
		record := buildObservedRecord(Session{ID: "abc", State: StateIdle}, "", "")

		gomega.Expect(record.Question).To(gomega.BeNil())
	})

	// The id must be the harness's tool-use id, never the per-call request id: a
	// resume mints a new request id, so a record keyed on it would supersede
	// every pending answer. Control: a record built from RequestID would read
	// "req-1" here.
	ginkgo.It("keys the question on the tool-use id, not the request id", func() {
		session := Session{
			ID:       "abc",
			State:    StateGenerating,
			Controls: Controls{ControlAnswer, ControlMessage},
			Question: &Question{
				RequestID:   "req-1",
				Kind:        AnswerKindPermission,
				ToolUseID:   "toolu_01",
				RequestedAt: time.Unix(1700000000, 0).UTC(),
			},
		}

		record := buildObservedRecord(session, "", "")

		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("toolu_01"))
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionPermission))
		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelPermissionTool))
		gomega.Expect(record.Question.OpenedAt).NotTo(gomega.BeNil())
	})

	// A resume re-mints the request id; the question id must not move with it.
	ginkgo.It("gives the same question id across a resume with a new request id", func() {
		before := buildObservedRecord(Session{
			ID:       "abc",
			State:    StateGenerating,
			Controls: Controls{ControlAnswer, ControlMessage},
			Question: &Question{
				RequestID:   "req-1",
				Kind:        AnswerKindPermission,
				ToolUseID:   "toolu_01",
				RequestedAt: time.Unix(1700000000, 0).UTC(),
			},
		}, "", "")
		after := buildObservedRecord(Session{
			ID:       "abc",
			State:    StateGenerating,
			Controls: Controls{ControlAnswer, ControlMessage},
			Question: &Question{
				RequestID:   "req-2",
				Kind:        AnswerKindPermission,
				ToolUseID:   "toolu_01",
				RequestedAt: time.Unix(1700000000, 0).UTC(),
			},
		}, "", "")

		gomega.Expect(before.Question).NotTo(gomega.BeNil())
		gomega.Expect(after.Question).NotTo(gomega.BeNil())
		gomega.Expect(after.Question.ID).To(gomega.Equal(before.Question.ID))
		gomega.Expect(after.Question.ID).To(gomega.Equal("toolu_01"))
	})

	// Two identical re-asks are two tool calls and carry two ids. Control: a
	// content-hash id would return the same id for both.
	ginkgo.It("gives two identical re-asks different ids", func() {
		ask := func(toolUseID string) *ObservedQuestion {
			return buildObservedRecord(Session{
				ID:       "abc",
				State:    StateGenerating,
				Controls: Controls{ControlAnswer, ControlMessage},
				Question: &Question{
					RequestID:   "req-" + toolUseID,
					Kind:        AnswerKindPermission,
					ToolUseID:   toolUseID,
					RequestedAt: time.Unix(1700000000, 0).UTC(),
				},
			}, "", "").Question
		}

		first := ask("toolu_01")
		second := ask("toolu_02")

		gomega.Expect(first).NotTo(gomega.BeNil())
		gomega.Expect(second).NotTo(gomega.BeNil())
		gomega.Expect(first.ID).To(gomega.Equal("toolu_01"))
		gomega.Expect(second.ID).To(gomega.Equal("toolu_02"))
		gomega.Expect(first.ID).NotTo(gomega.Equal(second.ID))
	})

	ginkgo.It("maps an AskUserQuestion park to the choice kind and carries its prompt", func() {
		session := Session{
			ID:       "abc",
			State:    StateGenerating,
			Controls: Controls{ControlAnswer, ControlMessage},
			Question: &Question{
				Kind:      AnswerKindQuestion,
				ToolUseID: "toolu_02",
				Questions: []QuestionPrompt{{
					Question: "Which branch?",
					Options: []QuestionOption{
						{Label: "main"},
						{Label: "dev"},
					},
				}},
			},
		}

		record := buildObservedRecord(session, "", "")

		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionChoice))
		gomega.Expect(record.Question.Text).To(gomega.Equal("Which branch?"))
		gomega.Expect(record.Question.Options).To(gomega.Equal([]string{"main", "dev"}))
	})

	ginkgo.It("reports no channel when the session carries no answer control", func() {
		session := Session{
			ID:       "abc",
			State:    StateGenerating,
			Controls: Controls{ControlMessage},
			Question: &Question{Kind: AnswerKindPermission, ToolUseID: "toolu_03"},
		}

		record := buildObservedRecord(session, "", "")

		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelNone))
	})

	ginkgo.It("keeps the question busy through a message_stop inside the turn", func() {
		// The whole point of the derivation: a message boundary inside a turn
		// changes nothing. Control: on the pre-fix revision this record reads
		// idle.
		c := &child{session: Session{ID: "abc", State: StateGenerating, Mode: "headless"}}

		c.applyStreamEvent(map[string]any{
			"type":  "stream_event",
			"event": map[string]any{"type": "message_stop"},
		})

		record := buildObservedRecord(c.session, "", "")

		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
	})

	// SC2's two remaining samples. The mapping table covers StateIdle → idle and
	// StateGenerating → busy, but what a reader relies on is the record derived from
	// the STREAM: a `result` event is what ends a turn, and a park is busy plus a
	// question rather than an activity of its own.
	ginkgo.It("reads idle once a result event ends the turn", func() {
		c := &child{session: Session{ID: "abc", State: StateGenerating, Mode: "headless"}}

		// Replayed folds only the state transition. The rest of applyResult is turn
		// bookkeeping — verdicts, the inbox, the terminal check — that needs a
		// running daemon, while the line under test is its first, unconditional one.
		// applyResult is the handler the stream's `case "result"` calls.
		c.applyResult(map[string]any{"type": "result"}, true)

		record := buildObservedRecord(c.session, "", "")

		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityIdle))
	})

	ginkgo.It("reads busy with the question when the session is parked", func() {
		c := &child{session: Session{ID: "abc", State: StateGenerating, Mode: "headless"}}
		c.setQuestion(Question{RequestID: "req-1", Kind: AnswerKindPermission, ToolUseID: "toolu_01"})

		// setQuestion parks without touching State, so the busy reading has to be
		// anchored on a turn that is actually open — otherwise this spec would pass
		// on a park that somehow landed while idle.
		gomega.Expect(c.session.State).To(gomega.Equal(StateGenerating))

		record := buildObservedRecord(c.session, "", "")

		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("toolu_01"))
		// The park sets the answer control, so the channel the record carries is the
		// permission tool — the same translation the open-question spec pins from the
		// other direction.
		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelPermissionTool))
	})
})

var _ = ginkgo.Describe("question close tracking", func() {
	park := func(requestID, toolUseID string) Question {
		return Question{
			RequestID: requestID,
			Kind:      AnswerKindPermission,
			ToolUseID: toolUseID,
		}
	}

	ginkgo.It("records the closed question and clears it on an answer", func() {
		c := &child{}
		c.setQuestion(park("req-1", "toolu_01"))

		c.clearQuestion("req-1", ObservedClosedByAnswer)

		gomega.Expect(c.session.Question).To(gomega.BeNil())
		gomega.Expect(c.closed).NotTo(gomega.BeNil())
		gomega.Expect(c.closed.QuestionID).To(gomega.Equal("toolu_01"))
		gomega.Expect(c.closed.By).To(gomega.Equal(ObservedClosedByAnswer))
	})

	ginkgo.It("leaves the park open when the request id does not match", func() {
		c := &child{}
		c.setQuestion(park("req-1", "toolu_01"))

		c.clearQuestion("req-other", ObservedClosedByAnswer)

		gomega.Expect(c.session.Question).NotTo(gomega.BeNil())
		gomega.Expect(c.closed).To(gomega.BeNil())
	})

	// R7: an overwrite that left the old park's waiter, timer and card alive. The
	// close must land in the SAME write that opens the new park, so a reader never
	// sees two open questions.
	ginkgo.It("closes the previous question as replaced when a new one opens", func() {
		c := &child{}
		c.setQuestion(park("req-1", "toolu_01"))

		c.setQuestion(park("req-2", "toolu_02"))

		gomega.Expect(c.session.Question).NotTo(gomega.BeNil())
		gomega.Expect(c.session.Question.RequestID).To(gomega.Equal("req-2"))
		gomega.Expect(c.closed).NotTo(gomega.BeNil())
		gomega.Expect(c.closed.QuestionID).To(gomega.Equal("toolu_01"))
		gomega.Expect(c.closed.By).To(gomega.Equal(ObservedClosedByReplaced))
	})

	// The third close path: a child stopped waiting on a request, so the park is
	// dropped without an answer. The record must carry the close like the answer
	// and replace paths do, or a reader cannot tell a forgotten park from one
	// still open.
	ginkgo.It("records the closed question as forgotten when ForgetQuestion drops the park", func() {
		ctx := context.Background()
		store := NewSessionStore(filepath.Join(ginkgo.GinkgoT().TempDir(), "sessions"))
		gomega.Expect(os.MkdirAll(store.Dir("abc"), 0o700)).To(gomega.Succeed())
		gomega.Expect(store.Save(ctx, SessionRecord{ID: "abc"})).To(gomega.Succeed())
		c := &child{id: "abc", session: Session{ID: "abc", State: StateGenerating}}
		c.setQuestion(park("req-1", "toolu_01"))
		pending := NewPending()
		pending.Register("req-1", park("req-1", "toolu_01"))
		s := &supervisor{
			ctx:      ctx,
			store:    store,
			sessions: map[string]*child{"abc": c},
			pending:  pending,
		}

		gomega.Expect(s.ForgetQuestion(ctx, "abc", "req-1")).To(gomega.Succeed())

		gomega.Expect(c.session.Question).To(gomega.BeNil())
		gomega.Expect(c.closed).NotTo(gomega.BeNil())
		gomega.Expect(c.closed.QuestionID).To(gomega.Equal("toolu_01"))
		gomega.Expect(c.closed.By).To(gomega.Equal(ObservedClosedByForget))
	})

	// The fourth close path: a park whose registration could not be persisted is
	// refused rather than held, because a successor would find neither the question
	// nor its timer. The record must carry the close like the answer, replaced and
	// forget paths do, or a reader sees a park that vanished with no close at all.
	//
	// ⚠️ This drives RegisterQuestion — the entry point — rather than calling
	// clearQuestion with the rejected word. A spec on the helper would pass while
	// the persist-failure branch stayed unexercised: the branch is what decides
	// that a park which cannot be persisted is refused, and it is the only caller
	// that emits this value.
	ginkgo.It("records the closed question as rejected when the park cannot be persisted", func() {
		ctx := context.Background()
		// The sessions root does not exist, so persistQuestion's Update fails at
		// Load with ENOENT — which is exactly the path that refuses the park.
		store := NewSessionStore(filepath.Join(ginkgo.GinkgoT().TempDir(), "sessions"))
		c := &child{id: "abc", session: Session{ID: "abc", State: StateGenerating}}
		s := &supervisor{
			ctx:      ctx,
			now:      libtime.NewCurrentDateTime(),
			store:    store,
			sessions: map[string]*child{"abc": c},
			pending:  NewPending(),
		}

		err := s.RegisterQuestion(ctx, "abc", park("req-1", "toolu_01"))

		// Only persistQuestion can fail in this setup, so the wrapped text pins the
		// branch rather than leaving "it errored somehow" as the assertion.
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("persist question for abc failed")))
		gomega.Expect(c.session.Question).To(gomega.BeNil())
		gomega.Expect(c.closed).NotTo(gomega.BeNil())
		gomega.Expect(c.closed.QuestionID).To(gomega.Equal("toolu_01"))
		gomega.Expect(c.closed.By).To(gomega.Equal(ObservedClosedByRejected))
		// A refused park leaves no waiter behind: a resolvable entry here would
		// let a later answer land against a question the record already closed.
		// Peek reports a forgotten request as a zero value rather than an error,
		// so an empty Question is the observable.
		left, peekErr := s.pending.Peek("req-1")
		gomega.Expect(peekErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(left.Question.RequestID).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the last close across the next park", func() {
		c := &child{}
		c.setQuestion(park("req-1", "toolu_01"))
		c.clearQuestion("req-1", ObservedClosedByAnswer)
		c.setQuestion(park("req-2", "toolu_02"))

		// The new park is open and the previous close is still readable: the record
		// carries both.
		gomega.Expect(c.session.Question).NotTo(gomega.BeNil())
		gomega.Expect(c.closed.QuestionID).To(gomega.Equal("toolu_01"))
	})

	ginkgo.It("does nothing when nothing is open", func() {
		c := &child{}

		c.clearQuestion("req-1", ObservedClosedByAnswer)

		gomega.Expect(c.closed).To(gomega.BeNil())
	})

	ginkgo.It("carries the close onto the published record", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			id:           "abc",
			session:      Session{ID: "abc", State: StateGenerating},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}
		c.setQuestion(park("req-1", "toolu_01"))
		c.clearQuestion("req-1", ObservedClosedByAnswer)

		c.publishRecord()

		record := <-c.recordQueue
		gomega.Expect(record.Question).To(gomega.BeNil())
		gomega.Expect(record.Closed).NotTo(gomega.BeNil())
		gomega.Expect(record.Closed.QuestionID).To(gomega.Equal("toolu_01"))
	})
})
