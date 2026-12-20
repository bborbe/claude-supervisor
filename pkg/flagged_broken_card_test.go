// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeBrokenBoard is an in-memory attention store for the broken-rows card: it
// collapses a push with the same producer and dedup key onto the open item, as
// the real store does, and records every push and close.
type fakeBrokenBoard struct {
	mu       sync.Mutex
	open     map[string]string // producer|key → item id
	payloads map[string]string // item id → last payload
	pushes   int
	closes   []string
	nextID   int
	postErr  error
	// lookupErr makes ExistingCard fail, as an unreachable store does.
	lookupErr error
}

func newFakeBrokenBoard() *fakeBrokenBoard {
	return &fakeBrokenBoard{open: map[string]string{}, payloads: map[string]string{}}
}

func (f *fakeBrokenBoard) Post(_ context.Context, req AttentionPostRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.postErr != nil {
		return "", f.postErr
	}
	f.pushes++
	key := req.ProducerID + "|" + req.DedupKey
	id, ok := f.open[key]
	if !ok {
		f.nextID++
		id = "item-" + string(rune('0'+f.nextID))
		f.open[key] = id
	}
	f.payloads[id] = req.Payload
	return id, nil
}

func (f *fakeBrokenBoard) Close(_ context.Context, itemID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes = append(f.closes, itemID)
	for key, id := range f.open {
		if id == itemID {
			delete(f.open, key)
		}
	}
	return nil
}

func (f *fakeBrokenBoard) ExistingCard(_ context.Context, producerID, dedupKey string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookupErr != nil {
		return "", f.lookupErr
	}
	return f.open[producerID+"|"+dedupKey], nil
}

// ack closes an item the way the operator does on the board: the item leaves the
// open set, and the producer is never told.
func (f *fakeBrokenBoard) ack(itemID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, id := range f.open {
		if id == itemID {
			delete(f.open, key)
		}
	}
}

// contextCheckingPoster records the context state the broken-card post ran with.
type contextCheckingPoster struct {
	err         error
	hasDeadline bool
}

func (p *contextCheckingPoster) Post(ctx context.Context, _ AttentionPostRequest) (string, error) {
	p.err = ctx.Err()
	_, p.hasDeadline = ctx.Deadline()
	return "item-detached", nil
}

func (f *fakeBrokenBoard) openCount(producerID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for key := range f.open {
		if strings.HasPrefix(key, producerID+"|") {
			count++
		}
	}
	return count
}

var _ = ginkgo.Describe("the broken-rows card", func() {
	var (
		board *fakeBrokenBoard
		tick  *FlaggedTick
		ctx   context.Context
	)
	const producer = brokenCardProducerPrefix + "private-personal"

	newBrokenTick := func(b *fakeBrokenBoard) *FlaggedTick {
		return &FlaggedTick{
			OwnVault:   DaemonVault{Name: "private-personal"},
			Poster:     b,
			CardCloser: b,
			OpenCards:  b,
			Logf:       func(string, ...any) {},
		}
	}
	broken := func(keys ...string) []RowStateEntry {
		out := make([]RowStateEntry, 0, len(keys)+1)
		out = append(out, RowStateEntry{Kind: "task", Key: "private-personal/task/ok", State: RowStateRunning})
		for _, key := range keys {
			out = append(out, RowStateEntry{Kind: "task", Key: key, State: RowStateBroken, Reason: "progress-stalled"})
		}
		return out
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		board = newFakeBrokenBoard()
		tick = newBrokenTick(board)
	})

	ginkgo.It("posts one card naming every broken row with its reason", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a", "private-personal/task/b"))
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(1))
		payload := board.payloads[board.open[producer+"|"+brokenCardDedupKey]]
		gomega.Expect(payload).To(gomega.ContainSubstring("2 flagged row(s) in private-personal are broken"))
		gomega.Expect(payload).To(gomega.ContainSubstring("- task private-personal/task/a — progress-stalled"))
		gomega.Expect(payload).To(gomega.ContainSubstring("- task private-personal/task/b — progress-stalled"))
		gomega.Expect(payload).NotTo(gomega.ContainSubstring("task/ok"))
	})

	// Measured live on v0.93.2 (2026-12-07): a flagged task and a flagged goal
	// shared one session id, so a card naming rows by key alone could not tell
	// them apart.
	ginkgo.It("names a task and a goal that share one session id as two separate lines", func() {
		const session = "a72e757d-fd2a-4249-9ac5-e1ff180b6aa1"
		tick.publishBrokenCard(ctx, []RowStateEntry{
			{Kind: "task", Key: session, State: RowStateBroken, Reason: "progress-stalled"},
			{Kind: "goal", Key: session, State: RowStateBroken, Reason: "stopped"},
		})
		payload := board.payloads[board.open[producer+"|"+brokenCardDedupKey]]
		gomega.Expect(payload).To(gomega.ContainSubstring("2 flagged row(s) in private-personal are broken"))
		gomega.Expect(payload).To(gomega.ContainSubstring("- task " + session + " — progress-stalled"))
		gomega.Expect(payload).To(gomega.ContainSubstring("- goal " + session + " — stopped"))
	})

	ginkgo.It("keeps the same card id and does not re-push on a tick with the same broken set", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		first := board.open[producer+"|"+brokenCardDedupKey]
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.Equal(1))
		gomega.Expect(board.open[producer+"|"+brokenCardDedupKey]).To(gomega.Equal(first))
	})

	// Measured live on v0.89.3 (2026-12-07): the operator acked the card on the
	// board, the broken set stayed the same, and the family read broken=2 with no
	// open card, because an unchanged set was never re-pushed.
	ginkgo.It("posts a new card on the next tick after the operator closed it, while the same rows stay broken", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		first := board.open[producer+"|"+brokenCardDedupKey]
		board.ack(first)
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(0))
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.Equal(2))
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(1))
		second := board.open[producer+"|"+brokenCardDedupKey]
		gomega.Expect(second).NotTo(gomega.Equal(first))
		gomega.Expect(board.payloads[second]).To(gomega.ContainSubstring("- task private-personal/task/a — progress-stalled"))
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.Equal(2))
	})

	ginkgo.It("does not re-push an unchanged card when the open-card read fails", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		board.lookupErr = errors.New("store unreachable")
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.Equal(1))
	})

	ginkgo.It("updates the same card in place when the broken set changes", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a", "private-personal/task/b"))
		first := board.open[producer+"|"+brokenCardDedupKey]
		tick.publishBrokenCard(ctx, broken("private-personal/task/b"))
		gomega.Expect(board.pushes).To(gomega.Equal(2))
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(1))
		gomega.Expect(board.open[producer+"|"+brokenCardDedupKey]).To(gomega.Equal(first))
		gomega.Expect(board.payloads[first]).NotTo(gomega.ContainSubstring("task/a"))
	})

	ginkgo.It("closes the card exactly once when the count reaches 0, and posts nothing after", func() {
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		id := board.open[producer+"|"+brokenCardDedupKey]
		tick.publishBrokenCard(ctx, broken())
		tick.publishBrokenCard(ctx, broken())
		gomega.Expect(board.closes).To(gomega.Equal([]string{id}))
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(0))
		gomega.Expect(board.pushes).To(gomega.Equal(1))
	})

	ginkgo.It("posts no empty card on a tick at 0 with no open card", func() {
		tick.publishBrokenCard(ctx, broken())
		gomega.Expect(board.pushes).To(gomega.BeZero())
		gomega.Expect(board.closes).To(gomega.BeEmpty())
	})

	ginkgo.It("closes a card the previous build left open on the first tick after start at 0", func() {
		previous := newBrokenTick(board)
		previous.publishBrokenCard(ctx, broken("private-personal/task/a"))
		leftOpen := board.open[producer+"|"+brokenCardDedupKey]
		gomega.Expect(leftOpen).NotTo(gomega.BeEmpty())

		restarted := newBrokenTick(board) // a fresh process: no in-memory item id
		restarted.publishBrokenCard(ctx, broken())
		gomega.Expect(board.closes).To(gomega.Equal([]string{leftOpen}))
		gomega.Expect(board.openCount(producer)).To(gomega.Equal(0))
	})

	ginkgo.It("leaves another family's card alone", func() {
		other := &FlaggedTick{
			OwnVault: DaemonVault{Name: "seibert-brogrammers"}, Poster: board,
			CardCloser: board, OpenCards: board, Logf: func(string, ...any) {},
		}
		other.publishBrokenCard(ctx, broken("seibert-brogrammers/task/x"))
		tick.publishBrokenCard(ctx, broken())
		gomega.Expect(board.openCount(brokenCardProducerPrefix + "seibert-brogrammers")).To(gomega.Equal(1))
		gomega.Expect(board.closes).To(gomega.BeEmpty())
	})

	ginkgo.It("retries the post on the next tick when the store refused it", func() {
		board.postErr = errors.New("store down")
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.BeZero())
		board.postErr = nil
		tick.publishBrokenCard(ctx, broken("private-personal/task/a"))
		gomega.Expect(board.pushes).To(gomega.Equal(1))
	})

	// Measured 2026-12-20: a budget-expired tick reached publishBrokenCard with
	// its body context already done, so every broken-card POST failed with
	// `context deadline exceeded`. The store calls must run on a detached,
	// bounded context so the card is still posted.
	ginkgo.It("posts on a detached bounded context when the tick's context has already expired", func() {
		expired, cancel := context.WithCancel(context.Background())
		cancel()
		poster := &contextCheckingPoster{}
		tick.Poster = poster
		tick.publishBrokenCard(expired, broken("private-personal/task/a"))
		gomega.Expect(poster.err).To(gomega.BeNil())
		gomega.Expect(poster.hasDeadline).To(gomega.BeTrue())
	})

	ginkgo.It("does nothing when no attention store is configured", func() {
		bare := &FlaggedTick{OwnVault: DaemonVault{Name: "private-personal"}, Logf: func(string, ...any) {}}
		gomega.Expect(func() { bare.publishBrokenCard(ctx, broken("private-personal/task/a")) }).NotTo(gomega.Panic())
	})
})

var _ = ginkgo.Describe("closing an attention card over HTTP", func() {
	ginkgo.It("posts to /api/1.0/attention/{id}/close with an empty body — a producer withdrawal, not an answer", func() {
		var (
			gotMethod string
			gotPath   string
			gotBody   []byte
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer server.Close()

		closer, ok := NewAttentionPoster(server.URL, nil).(AttentionCloser)
		gomega.Expect(ok).To(gomega.BeTrue(), "the poster also closes")
		gomega.Expect(closer.Close(context.Background(), "abc123")).To(gomega.Succeed())
		gomega.Expect(gotMethod).To(gomega.Equal(http.MethodPost))
		gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/attention/abc123/close"))
		gomega.Expect(gotBody).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a refused close as an error", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		closer, ok := NewAttentionPoster(server.URL, nil).(AttentionCloser)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(closer.Close(context.Background(), "gone")).To(gomega.HaveOccurred())
	})
})
