// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingSessionRecordWriter records every record it is handed.
type recordingSessionRecordWriter struct {
	mutex   sync.Mutex
	records []ObservedRecord
	tokens  []string
	seen    chan struct{}
}

func (w *recordingSessionRecordWriter) Post(
	_ context.Context, token string, record ObservedRecord,
) error {
	w.mutex.Lock()
	w.records = append(w.records, record)
	w.tokens = append(w.tokens, token)
	w.mutex.Unlock()
	if w.seen != nil {
		select {
		case w.seen <- struct{}{}:
		default:
		}
	}
	return nil
}

func (w *recordingSessionRecordWriter) snapshot() []ObservedRecord {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	out := make([]ObservedRecord, len(w.records))
	copy(out, w.records)
	return out
}

// headlessLookup is a set of session ids the test declares headless.
type headlessLookup map[string]bool

func (l headlessLookup) Headless(_ context.Context, sessionID string) bool {
	return l[sessionID]
}

var _ = ginkgo.Describe("publishRecord", func() {
	ginkgo.It("does nothing without a writer", func() {
		c := &child{
			session:     Session{ID: "abc", State: StateIdle},
			recordQueue: make(chan ObservedRecord, 1),
		}

		c.publishRecord()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(0))
	})

	// No token means the store would answer 403. Publishing anyway would fill the
	// log with refusals for a child that is simply unrecorded.
	ginkgo.It("does nothing without a token", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateIdle},
			recordWriter: writer,
			recordQueue:  make(chan ObservedRecord, 1),
		}

		c.publishRecord()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(0))
	})

	// The queue is size one and a publish REPLACES: the reader needs the latest
	// state, and an intermediate busy between two busy samples carries nothing.
	ginkgo.It("replaces an unposted record rather than blocking or growing", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateIdle},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		c.publishRecord()
		c.session.State = StateGenerating
		c.publishRecord()
		c.session.State = StateExited
		c.publishRecord()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(1))
		gomega.Expect((<-c.recordQueue).Activity).To(gomega.Equal(ObservedActivityExited))
	})

	ginkgo.It("carries the child's session identity and mode", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateGenerating, Mode: "headless", Role: "agent"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		c.publishRecord()

		record := <-c.recordQueue
		gomega.Expect(record.SessionID).To(gomega.Equal("abc"))
		gomega.Expect(record.SessionType).To(gomega.Equal("headless"))
		gomega.Expect(record.Role).To(gomega.Equal("worker"))
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
	})

	// ⚠️ The tailer publishes after EVERY event line, and a streaming turn emits a
	// `stream_event` line per delta while the state stays busy. An unchanged
	// record must not be queued again — those per-delta posts were 5 busy sessions
	// sending 54.9 % of 44,597 POSTs in 18.5 min.
	ginkgo.It("drops a record identical to the last one published", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateGenerating, Mode: "headless"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		c.publishRecord()
		gomega.Expect(c.recordQueue).To(gomega.HaveLen(1))
		<-c.recordQueue

		for range 20 {
			c.publishRecord()
		}

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(0))
	})

	// A real state change must still be queued at once — it must not wait for the
	// 30 s re-post.
	ginkgo.It("queues a changed record immediately", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateGenerating, Mode: "headless"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}
		c.publishRecord()
		<-c.recordQueue

		c.mutex.Lock()
		c.session.Question = &Question{ToolUseID: "tool-1", Kind: AnswerKindPermission}
		c.mutex.Unlock()
		c.publishRecord()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(1))
		record := <-c.recordQueue
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("tool-1"))
	})

	// An owner change alone is a real state change: sameObservedRecord compares
	// Owner, so the poster must not drop the new record as a duplicate.
	ginkgo.It("queues a record whose owner changed", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateIdle, Mode: "headless", Owner: "fleet"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}
		c.publishRecord()
		<-c.recordQueue

		c.mutex.Lock()
		c.session.Owner = "goal:Goal One"
		c.mutex.Unlock()
		c.publishRecord()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(1))
		record := <-c.recordQueue
		gomega.Expect(record.Owner).To(gomega.Equal("goal:Goal One"))
	})

	// The forced publish is the 30 s re-post: it queues even an unchanged record.
	ginkgo.It("queues an unchanged record when forced", func() {
		writer := &recordingSessionRecordWriter{}
		c := &child{
			session:      Session{ID: "abc", State: StateIdle, Mode: "headless"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}
		c.publishRecord()
		<-c.recordQueue

		c.publishRecordForced()

		gomega.Expect(c.recordQueue).To(gomega.HaveLen(1))
	})
})

var _ = ginkgo.Describe("runRecordPoster", func() {
	ginkgo.It("posts a queued record with the child's token", func() {
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 4)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &child{
			id:           "abc",
			ctx:          ctx,
			session:      Session{ID: "abc", State: StateGenerating},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		done := make(chan struct{})
		go func() { defer close(done); c.runRecordPoster() }()
		c.publishRecord()

		gomega.Eventually(func() int { return len(writer.snapshot()) }).Should(gomega.Equal(1))
		gomega.Expect(writer.tokens).To(gomega.ConsistOf("tok"))
		gomega.Expect(writer.snapshot()[0].Activity).To(gomega.Equal(ObservedActivityBusy))

		cancel()
		gomega.Eventually(done).Should(gomega.BeClosed())
	})

	// Repeated events that do not change the state post ONCE, and a state change
	// posts immediately — the sender-side cut for the per-event POST storm.
	ginkgo.It("posts once for repeated unchanged events and at once on a state change", func() {
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &child{
			id:           "abc",
			ctx:          ctx,
			session:      Session{ID: "abc", State: StateGenerating, Mode: "headless"},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}
		done := make(chan struct{})
		go func() { defer close(done); c.runRecordPoster() }()

		for range 50 {
			c.publishRecord()
		}
		gomega.Eventually(func() int { return len(writer.snapshot()) }, time.Second).
			Should(gomega.Equal(1))
		gomega.Consistently(func() int { return len(writer.snapshot()) },
			100*time.Millisecond, 10*time.Millisecond).Should(gomega.Equal(1))

		c.mutex.Lock()
		c.session.State = StateIdle
		c.mutex.Unlock()
		c.publishRecord()
		gomega.Eventually(func() int { return len(writer.snapshot()) }, time.Second).
			Should(gomega.Equal(2))
		records := writer.snapshot()
		gomega.Expect(records[1].Activity).To(gomega.Equal(ObservedActivityIdle))

		cancel()
		gomega.Eventually(done).Should(gomega.BeClosed())
	})

	ginkgo.It("stops when the child's lifetime ends", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := &child{
			id:           "abc",
			ctx:          ctx,
			recordWriter: &recordingSessionRecordWriter{},
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		done := make(chan struct{})
		go func() { defer close(done); c.runRecordPoster() }()

		gomega.Eventually(done).Should(gomega.BeClosed())
	})

	// The last record is the one carrying `exited`, and no further event will
	// refresh it. A poster that exited without draining would lose exactly the
	// state a reader most needs.
	ginkgo.It("posts the last queued record and stops when the tailer ends", func() {
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 4)}
		tailDone := make(chan struct{})
		c := &child{
			id:           "abc",
			ctx:          context.Background(),
			tailDone:     tailDone,
			session:      Session{ID: "abc", State: StateExited},
			recordWriter: writer,
			recordToken:  "tok",
			recordQueue:  make(chan ObservedRecord, 1),
		}

		done := make(chan struct{})
		go func() { defer close(done); c.runRecordPoster() }()
		c.publishRecord()
		close(tailDone)

		gomega.Eventually(done).Should(gomega.BeClosed())
		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(writer.snapshot()[0].Activity).To(gomega.Equal(ObservedActivityExited))
	})
})

var _ = ginkgo.Describe("supervisor.Headless", func() {
	ginkgo.It("reports a headless child this wrapper holds", func() {
		s := &supervisor{sessions: map[string]*child{
			"abc": {id: "abc", session: Session{Mode: "headless"}},
		}}

		gomega.Expect(s.Headless(context.Background(), "abc")).To(gomega.BeTrue())
	})

	ginkgo.It("reports false for a tab", func() {
		s := &supervisor{sessions: map[string]*child{
			"tab": {id: "tab", session: Session{Mode: "interactive"}},
		}}

		gomega.Expect(s.Headless(context.Background(), "tab")).To(gomega.BeFalse())
	})

	ginkgo.It("reports false for an unknown id", func() {
		s := &supervisor{sessions: map[string]*child{}}

		gomega.Expect(s.Headless(context.Background(), "nope")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("HeartbeatPoster with a headless lookup", func() {
	ginkgo.It("skips a headless child whose state the record owns", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(dir, registryFile{
			PID: os.Getpid(), SessionID: "headless-one", Status: "idle", Cwd: "/tmp",
		})

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(
			NewSessionRegistry(dir), client, nil, time.Hour,
			WithHeadlessLookup(headlessLookup{"headless-one": true}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = poster.Run(ctx) }()

		// Give the immediate first round room to run, then assert nothing landed.
		gomega.Consistently(func() int { return len(client.snapshot()) }, 200*time.Millisecond).
			Should(gomega.Equal(0))
	})

	ginkgo.It("still stamps a session the lookup does not claim", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(dir, registryFile{
			PID: os.Getpid(), SessionID: "tab-one", Status: "idle", Cwd: "/tmp",
		})

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(
			NewSessionRegistry(dir), client, nil, time.Hour,
			WithHeadlessLookup(headlessLookup{}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = poster.Run(ctx) }()

		gomega.Eventually(func() int { return len(client.snapshot()) }).Should(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("runRecordPoster re-post", func() {
	newChild := func(writer *recordingSessionRecordWriter) (*child, context.CancelFunc, chan struct{}) {
		ctx, cancel := context.WithCancel(context.Background())
		c := &child{
			id:           "abc",
			ctx:          ctx,
			tailDone:     make(chan struct{}),
			session:      Session{ID: "abc", State: StateIdle, Mode: "headless", Role: RoleAgent},
			recordWriter: writer,
			recordQueue:  make(chan ObservedRecord, 1),
			recordToken:  "tok",
		}
		done := make(chan struct{})
		go func() { c.runRecordPoster(); close(done) }()
		return c, cancel, done
	}

	ginkgo.It("re-posts a quiet child's unchanged record and stops when the session exits", func() {
		previous := headlessRecordRepostInterval
		headlessRecordRepostInterval = 20 * time.Millisecond
		defer func() { headlessRecordRepostInterval = previous }()

		writer := &recordingSessionRecordWriter{}
		c, cancel, done := newChild(writer)
		defer cancel()

		gomega.Eventually(func() int { return len(writer.snapshot()) }, time.Second, 5*time.Millisecond).
			Should(gomega.BeNumerically(">=", 3))

		close(c.tailDone)
		gomega.Eventually(done, time.Second).Should(gomega.BeClosed())
		after := len(writer.snapshot())
		gomega.Consistently(func() int { return len(writer.snapshot()) },
			100*time.Millisecond, 10*time.Millisecond).Should(gomega.Equal(after))
	})

	// A re-post is a snapshot of NOW: it must carry the current question (nil once
	// closed) and never bring back a question that has since closed.
	ginkgo.It("re-posts the current state, never a closed question", func() {
		previous := headlessRecordRepostInterval
		headlessRecordRepostInterval = 20 * time.Millisecond
		defer func() { headlessRecordRepostInterval = previous }()

		writer := &recordingSessionRecordWriter{}
		c, cancel, done := newChild(writer)
		defer cancel()

		c.mutex.Lock()
		c.session.Question = &Question{ToolUseID: "tool-1", Kind: AnswerKindPermission}
		c.mutex.Unlock()
		c.publishRecord()
		gomega.Eventually(func() []ObservedRecord {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		c.mutex.Lock()
		c.session.Question = nil
		c.closed = &ObservedClosed{QuestionID: "tool-1", By: ObservedClosedByAnswer}
		c.mutex.Unlock()
		c.publishRecord()

		gomega.Eventually(func() bool {
			records := writer.snapshot()
			last := records[len(records)-1]
			return last.Question == nil && last.Closed != nil
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		// Every later re-post still carries the cleared question.
		before := len(writer.snapshot())
		gomega.Eventually(func() int { return len(writer.snapshot()) },
			time.Second, 5*time.Millisecond).Should(gomega.BeNumerically(">", before+1))
		for _, record := range writer.snapshot()[before:] {
			gomega.Expect(record.Question).To(gomega.BeNil())
		}

		close(c.tailDone)
		gomega.Eventually(done, time.Second).Should(gomega.BeClosed())
	})
})
