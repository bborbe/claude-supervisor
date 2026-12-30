// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strconv"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/a2a"
)

// fakeGateCardStore is the local attention board the poll raises an
// operator-tier gate on. It records every card and lets a test answer one.
type fakeGateCardStore struct {
	mu       sync.Mutex
	posts    []AttentionPostRequest
	items    map[string]AttentionItem
	closed   []string
	nextID   int
	postErr  error
	fetchErr error
	closeErr error
}

func newFakeGateCardStore() *fakeGateCardStore {
	return &fakeGateCardStore{items: map[string]AttentionItem{}}
}

func (f *fakeGateCardStore) Post(
	_ context.Context,
	request AttentionPostRequest,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.postErr != nil {
		return "", f.postErr
	}
	f.posts = append(f.posts, request)
	f.nextID++
	id := "card-" + strconv.Itoa(f.nextID)
	f.items[id] = AttentionItem{ItemID: id, State: "open"}
	return id, nil
}

func (f *fakeGateCardStore) Fetch(_ context.Context, itemID string) (AttentionItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fetchErr != nil {
		return AttentionItem{}, f.fetchErr
	}
	return f.items[itemID], nil
}

func (f *fakeGateCardStore) Close(_ context.Context, itemID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, itemID)
	return nil
}

func (f *fakeGateCardStore) posted() []AttentionPostRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]AttentionPostRequest(nil), f.posts...)
}

// answer records the operator's board answer: an operator arm, no resolved_by,
// and a browser client that reports no automation.
func (f *fakeGateCardStore) answer(itemID, decision string) {
	automation := false
	f.answerWith(itemID, func(item *AttentionItem) {
		item.State = "answered"
		item.Decision = decision
		item.AnsweredBy = "operator"
		item.AnsweredClient = &AttentionAnsweredClient{
			UserAgent:  "Mozilla/5.0",
			RemoteAddr: "127.0.0.1:52344",
			Automation: &automation,
		}
	})
}

func (f *fakeGateCardStore) answerWith(itemID string, mutate func(*AttentionItem)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := f.items[itemID]
	mutate(&item)
	f.items[itemID] = item
}

func (f *fakeGateCardStore) closeItem(itemID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := f.items[itemID]
	item.State = "closed"
	f.items[itemID] = item
}

func (f *fakeGateCardStore) closedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.closed...)
}

var _ = ginkgo.Describe("GateAnswerPoll operator-tier card", func() {
	var (
		ctx       context.Context
		store     *fakeGateCardStore
		poll      *GateAnswerPoll
		logBuffer *bytes.Buffer
		origLog   io.Writer
	)

	// operatorTierItem is the guard's operator verdict: a secret path is an
	// operator form of NotebookEdit, not its benign /tmp form.
	operatorTierItem := func(id string) GatePermissionItem {
		return GatePermissionItem{
			ID:           id,
			ToolName:     "NotebookEdit",
			Description:  "edit a notebook",
			InputPreview: `{"notebook_path":"/tmp/.ssh/id_rsa"}`,
		}
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		store = newFakeGateCardStore()
		manager := a2a.NewManager(nil, nil, a2a.Config{GateAnswerAllowlist: []string{"Write"}})
		poll = NewGateAnswerPoll(manager, PermissionTierGuard{}, store)
		logBuffer = &bytes.Buffer{}
		origLog = log.Writer()
		log.SetOutput(logBuffer)
	})

	ginkgo.AfterEach(func() {
		log.SetOutput(origLog)
	})

	useRoster := func(agents ...*a2a.Agent) {
		poll.listAgents = func() []*a2a.Agent { return agents }
	}

	ginkgo.It("raises an operator-tier gate on the board and posts nothing to the worker", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		posts := store.posted()
		gomega.Expect(posts).To(gomega.HaveLen(1))
		gomega.Expect(posts[0].AnswerMechanism).To(gomega.Equal("permission"))
		gomega.Expect(posts[0].InterruptClass).To(gomega.Equal("approve"))
		gomega.Expect(posts[0].ProducerKind).To(gomega.Equal("session"))
		gomega.Expect(posts[0].Payload).To(gomega.ContainSubstring("NotebookEdit"))
		gomega.Expect(posts[0].Payload).NotTo(gomega.ContainSubstring(".ssh"))
		gomega.Expect(posts[0].Payload).NotTo(gomega.ContainSubstring("edit a notebook"))
		gomega.Expect(posts[0].ExpiresAt).NotTo(gomega.BeEmpty())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("gate-asked item=p1 agent=a1"))

		// A second tick does not mint a second card for the same gate.
		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))
	})

	ginkgo.It("posts the operator's allow verdict back to the worker", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID:      "p1",
			Allow:   true,
			Message: "answered on the attention board",
		}}))
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring(
			"gate-answered item=p1 daemon=claude-wrapper-", // prefix; pid follows
		))
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("tool=NotebookEdit allow=true board=card-1"))

		// The settled card is forgotten, so a later tick posts nothing more.
		poll.pollOnce(ctx)
		gomega.Expect(worker.answered()).To(gomega.HaveLen(1))
	})

	ginkgo.It("posts the operator's deny verdict back to the worker", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "deny")

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID:      "p1",
			Allow:   false,
			Message: "answered on the attention board",
		}}))
	})

	ginkgo.It("does not release a card answered by a session (resolved_by set)", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answerWith("card-1", func(item *AttentionItem) {
			item.State = "answered"
			item.Decision = "allow"
			item.AnsweredBy = "operator"
			item.ResolvedBy = "some-session-id"
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())

		// A rejected answer is not re-raised as a fresh card on the next tick.
		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not release a card whose client reported automation", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			automated := true
			item.AnsweredClient.Automation = &automated
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})

	ginkgo.It("does not release a card whose client is not a local browser", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			item.AnsweredClient = &AttentionAnsweredClient{
				UserAgent:  "curl/8.4.0",
				RemoteAddr: "10.0.0.5:4444",
			}
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})

	ginkgo.It("does not release a card answered by a non-operator arm", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			item.AnsweredBy = "supervisor:gate-answerer"
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})

	ginkgo.It("forgets a card that closed without a verdict", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.closeItem("card-1")

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		gomega.Expect(poll.cards).To(gomega.BeEmpty())
	})

	ginkgo.It("withdraws the card when the gate leaves the worker's pending list", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		worker.mu.Lock()
		worker.items = nil
		worker.mu.Unlock()

		poll.pollOnce(ctx)

		gomega.Expect(store.closedIDs()).To(gomega.Equal([]string{"card-1"}))
		gomega.Expect(poll.cards).To(gomega.BeEmpty())
		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the gate pending when the board post fails and retries next tick", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))
		store.postErr = errors.New("store down")

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		gomega.Expect(poll.cards).To(gomega.BeEmpty())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("post operator card"))

		store.mu.Lock()
		store.postErr = nil
		store.mu.Unlock()
		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))
	})

	ginkgo.It("leaves an operator-tier gate pending with no board wired", func() {
		poll.store = nil
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		gomega.Expect(poll.cards).To(gomega.BeEmpty())
	})

	ginkgo.It("releases a held card (open with answered_at) on the operator's answer", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			item.State = "open"
			item.AnsweredAt = "2026-12-30T19:00:00Z"
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID:      "p1",
			Allow:   true,
			Message: "answered on the attention board",
		}}))
	})

	ginkgo.It("does not release a card reopened after a failed delivery", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			item.State = "open"
			item.AnsweredAt = "2026-12-30T19:00:00Z"
			item.AnswerDelivery = "failed_returned"
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})

	ginkgo.It("closes the card once its verdict is posted to the worker", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.HaveLen(1))
		gomega.Expect(store.closedIDs()).To(gomega.Equal([]string{"card-1"}))
	})

	ginkgo.It("forgets a pruned card so the pending gate is raised again", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.mu.Lock()
		store.fetchErr = &AttentionStoreError{Code: 404}
		store.mu.Unlock()

		poll.pollOnce(ctx)

		gomega.Expect(poll.cards).To(gomega.BeEmpty())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("was pruned"))

		store.mu.Lock()
		store.fetchErr = nil
		store.mu.Unlock()
		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(2))
		gomega.Expect(store.posted()[0].DedupKey).To(gomega.Equal(store.posted()[1].DedupKey))
	})

	ginkgo.It("withdraws the card when its agent leaves the roster", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))

		useRoster()
		poll.pollOnce(ctx)

		gomega.Expect(store.closedIDs()).To(gomega.Equal([]string{"card-1"}))
		gomega.Expect(poll.cards).To(gomega.BeEmpty())
	})

	ginkgo.It("withdraws the old card when a gate id is reused for a different tool", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))

		worker.mu.Lock()
		worker.items = []GatePermissionItem{{
			ID:           "p1",
			ToolName:     "Write",
			InputPreview: `{"file_path":"/tmp/.ssh/id_rsa","content":"x"}`,
		}}
		worker.mu.Unlock()

		poll.pollOnce(ctx)

		gomega.Expect(store.closedIDs()).To(gomega.Equal([]string{"card-1"}))
		gomega.Expect(store.posted()).To(gomega.HaveLen(2))
		gomega.Expect(store.posted()[1].Payload).To(gomega.ContainSubstring("Write"))
	})

	ginkgo.It("raises a fresh card when a gate id is reused for the same tool with a different input", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		gomega.Expect(store.posted()).To(gomega.HaveLen(1))

		worker.mu.Lock()
		worker.items = []GatePermissionItem{{
			ID:           "p1",
			ToolName:     "NotebookEdit",
			InputPreview: `{"notebook_path":"/tmp/.ssh/other_key"}`,
		}}
		worker.mu.Unlock()

		poll.pollOnce(ctx)

		gomega.Expect(store.closedIDs()).To(gomega.Equal([]string{"card-1"}))
		gomega.Expect(store.posted()).To(gomega.HaveLen(2))
		gomega.Expect(store.posted()[0].DedupKey).NotTo(gomega.Equal(store.posted()[1].DedupKey))
	})

	ginkgo.It("forgets a card the store refuses to close (4xx) instead of retrying forever", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		worker.mu.Lock()
		worker.items = nil
		worker.mu.Unlock()
		store.mu.Lock()
		store.closeErr = &AttentionStoreError{Code: 409}
		store.mu.Unlock()

		poll.pollOnce(ctx)

		gomega.Expect(poll.cards).To(gomega.BeEmpty())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("refused 409 — forgotten"))
	})

	ginkgo.It("releases a card answered and later closed", func() {
		worker := newGateTestWorker(operatorTierItem("p1"))
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)
		store.answer("card-1", "allow")
		store.answerWith("card-1", func(item *AttentionItem) {
			item.State = "closed"
			item.AnsweredAt = "2026-12-30T19:00:00Z"
		})

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.HaveLen(1))
	})

	ginkgo.It("raises no card for a gate whose tool name is empty", func() {
		worker := newGateTestWorker(GatePermissionItem{
			ID:           "p1",
			ToolName:     "",
			InputPreview: `{}`,
		})
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(store.posted()).To(gomega.BeEmpty())
		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
	})
})
