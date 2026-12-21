// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeLapseBoard is the attention store for one test: it posts, looks up, lists
// and closes cards, so a Tick's whole card lifecycle is observable.
type fakeLapseBoard struct {
	items     []BoardItem
	posts     []AttentionPostRequest
	closed    []string
	seq       int
	failPosts int
}

func (b *fakeLapseBoard) Post(_ context.Context, request AttentionPostRequest) (string, error) {
	if b.failPosts > 0 {
		b.failPosts--
		return "", fmt.Errorf("store down")
	}
	b.seq++
	id := fmt.Sprintf("card-%d", b.seq)
	b.posts = append(b.posts, request)
	b.items = append(b.items, BoardItem{
		ItemID:     id,
		ProducerID: request.ProducerID,
		DedupKey:   request.DedupKey,
		Payload:    request.Payload,
		State:      "open",
		CreatedAt:  time.Now().Format(time.RFC3339),
	})
	return id, nil
}

func (b *fakeLapseBoard) ExistingCard(_ context.Context, producerID, dedupKey string) (string, error) {
	for _, item := range b.items {
		if item.State == "open" && item.ProducerID == producerID && item.DedupKey == dedupKey {
			return item.ItemID, nil
		}
	}
	return "", nil
}

func (b *fakeLapseBoard) Close(_ context.Context, itemID string) error {
	b.closed = append(b.closed, itemID)
	for i := range b.items {
		if b.items[i].ItemID == itemID {
			b.items[i].State = "closed"
		}
	}
	return nil
}

func (b *fakeLapseBoard) Open(_ context.Context) ([]BoardItem, error) {
	var open []BoardItem
	for _, item := range b.items {
		if item.State == "open" {
			open = append(open, item)
		}
	}
	return open, nil
}

func (b *fakeLapseBoard) openLapseCards() []BoardItem {
	var open []BoardItem
	for _, item := range b.items {
		if item.State == "open" && item.ProducerID == ManagerLivenessProducerID {
			open = append(open, item)
		}
	}
	return open
}

var _ = ginkgo.Describe("ManagerLivenessJob lapse cards", func() {
	ctx := context.Background()

	ginkgo.BeforeEach(func() {
		gomega.Expect(os.Setenv("MANAGER_LIVENESS_STATE_DIR", ginkgo.GinkgoT().TempDir())).
			To(gomega.Succeed())
	})
	ginkgo.AfterEach(func() {
		_ = os.Unsetenv("MANAGER_LIVENESS_STATE_DIR")
	})

	// touchCadence writes a subject's cadence record with an explicit mtime —
	// `--arm`'s write, the signal the card's re-arm comparison reads.
	touchCadence := func(slug string, at time.Time) {
		path := filepath.Join(os.Getenv("MANAGER_LIVENESS_STATE_DIR"), slug+".cadence")
		gomega.Expect(os.WriteFile(path, []byte("60\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, at, at)).To(gomega.Succeed())
	}

	newJob := func(dir, output string, code int, board *fakeLapseBoard) (*ManagerLivenessJob, *[]string) {
		lines := &[]string{}
		return &ManagerLivenessJob{
			Dir:           dir,
			Check:         func(context.Context) (string, int, error) { return output, code, nil },
			Publish:       func(context.Context, string) error { return nil },
			MarkDelivered: func(context.Context, string) error { return nil },
			Poster:        board,
			Cards:         board,
			CardCloser:    board,
			OpenCards:     board,
			SessionID:     func(string) string { return "sess-1234" },
			Logf:          func(line string) { *lines = append(*lines, line) },
		}, lines
	}

	const lapsedLine = "LAPSED goal--lapsed-goal age=12194s limit=5717s " +
		"period=5537s(goal-tier observed) bound=11075s(2x observed) work=1053s " +
		"lapsed (no round past the cap; work 1053s ago) crossing=2026-12-20T22:00:00Z"

	ginkgo.It("posts one card naming subject, session and age, and logs lapses=1", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now().Add(-time.Hour))
		board := &fakeLapseBoard{}
		job, lines := newJob(dir, lapsedLine, lapseOwedExitCode, board)

		job.TickAndLog(ctx)

		gomega.Expect(board.posts).To(gomega.HaveLen(1))
		gomega.Expect(board.posts[0].ProducerID).To(gomega.Equal(ManagerLivenessProducerID))
		gomega.Expect(board.posts[0].DedupKey).To(gomega.Equal(ManagerLivenessCardPrefix + "goal--lapsed-goal"))
		gomega.Expect(board.posts[0].Payload).To(gomega.ContainSubstring("goal--lapsed-goal"))
		gomega.Expect(board.posts[0].Payload).To(gomega.ContainSubstring("sess-1234"))
		gomega.Expect(board.posts[0].Payload).To(gomega.ContainSubstring("12194s"))
		gomega.Expect(*lines).To(gomega.ContainElement(gomega.ContainSubstring("lapses=1")))

		// A second tick while the subject is still LAPSED adds no second card.
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.posts).To(gomega.HaveLen(1))
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))
	})

	ginkgo.It("keeps the card while the checker stays silent after the ack, and clears it when the manager arms", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now().Add(-time.Hour))
		board := &fakeLapseBoard{}
		job, _ := newJob(dir, lapsedLine, lapseOwedExitCode, board)
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))

		// The ack landed: the checker now reports nothing owed while the manager
		// is still lapsed. The card must stay.
		job.Check = func(context.Context) (string, int, error) { return "", 0, nil }
		_, _, err = job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))
		gomega.Expect(board.closed).To(gomega.BeEmpty())

		// The manager re-armed: its cadence record is newer than the card.
		touchCadence("goal--lapsed-goal", time.Now().Add(time.Second))
		_, _, err = job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.BeEmpty())
		gomega.Expect(board.closed).To(gomega.Equal([]string{"card-1"}))
	})

	ginkgo.It("clears a card left open before a daemon restart once the manager armed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now())
		board := &fakeLapseBoard{
			items: []BoardItem{{
				ItemID:     "card-old",
				ProducerID: ManagerLivenessProducerID,
				DedupKey:   ManagerLivenessCardPrefix + "goal--lapsed-goal",
				State:      "open",
				CreatedAt:  time.Now().Add(-time.Hour).Format(time.RFC3339),
			}},
		}
		job, _ := newJob(dir, "", 0, board)
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.BeEmpty())
		gomega.Expect(board.closed).To(gomega.Equal([]string{"card-old"}))
	})

	ginkgo.It("keeps a pre-restart card whose manager has not armed since", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now().Add(-time.Hour))
		board := &fakeLapseBoard{
			items: []BoardItem{{
				ItemID:     "card-old",
				ProducerID: ManagerLivenessProducerID,
				DedupKey:   ManagerLivenessCardPrefix + "goal--lapsed-goal",
				State:      "open",
				CreatedAt:  time.Now().Format(time.RFC3339),
			}},
		}
		job, _ := newJob(dir, "", 0, board)
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))
		gomega.Expect(board.closed).To(gomega.BeEmpty())
	})

	ginkgo.It("posts no card for the healthy, sleeping, stood-down or STALE states", func() {
		dir := ginkgo.GinkgoT().TempDir()
		for _, tc := range []struct {
			name   string
			output string
			code   int
		}{
			{"OK", "OK goal--a age=10s limit=240s period=60s(reported) work=none", 0},
			{"WORKING", "WORKING goal--a age=260s limit=240s period=60s(reported) work=60s working", 0},
			{"IDLE", "IDLE goal--a age=400s limit=240s period=60s(reported) work=none gate-driven", 0},
			{"SLEEPING", "SLEEPING goal--a until 2026-12-20T23:00:00Z (300s remaining)", 0},
			{"STOPPED", "STOPPED goal--stood-down age=700s threshold=600s crossing=2026-12-20T22:00:00Z", lapseOwedExitCode},
			{"STALE", "STALE goal--stale age=400s limit=240s period=60s(reported) work=none", lapseOwedExitCode},
		} {
			board := &fakeLapseBoard{}
			job, _ := newJob(dir, tc.output, tc.code, board)
			_, _, err := job.Tick(ctx)
			gomega.Expect(err).ToNot(gomega.HaveOccurred(), tc.name)
			gomega.Expect(board.posts).To(gomega.BeEmpty(), tc.name)
		}
	})

	ginkgo.It("retries a failed card post on the next tick after the escalation was acked", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now().Add(-time.Hour))
		board := &fakeLapseBoard{failPosts: 1}
		job, _ := newJob(dir, lapsedLine, lapseOwedExitCode, board)
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.BeEmpty())

		// The escalation was acked, so the checker emits nothing — the card is
		// still owed and the next tick retries it.
		job.Check = func(context.Context) (string, int, error) { return "", 0, nil }
		_, _, err = job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))
		gomega.Expect(board.posts).To(gomega.HaveLen(1))
	})

	ginkgo.It("replaces a stale pre-restart card with a fresh one for a new lapse", func() {
		dir := ginkgo.GinkgoT().TempDir()
		touchCadence("goal--lapsed-goal", time.Now().Add(-time.Minute))
		board := &fakeLapseBoard{
			items: []BoardItem{{
				ItemID:     "card-old",
				ProducerID: ManagerLivenessProducerID,
				DedupKey:   ManagerLivenessCardPrefix + "goal--lapsed-goal",
				State:      "open",
				CreatedAt:  time.Now().Add(-time.Hour).Format(time.RFC3339),
			}},
		}
		job, _ := newJob(dir, lapsedLine, lapseOwedExitCode, board)
		_, _, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(board.closed).To(gomega.Equal([]string{"card-old"}))
		gomega.Expect(board.openLapseCards()).To(gomega.HaveLen(1))
		gomega.Expect(board.openLapseCards()[0].ItemID).To(gomega.Equal("card-1"))
	})

	ginkgo.It("reads the legacy unprefixed session marker as a fallback", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "lapsed-goal.session"),
			[]byte("sess-legacy\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("MANAGER_LIVENESS_STATE_DIR", dir)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("MANAGER_LIVENESS_STATE_DIR") }()
		gomega.Expect(managerLivenessSessionID("goal--lapsed-goal")).To(gomega.Equal("sess-legacy"))
	})

	ginkgo.It("words a LAPSED escalation as a lapse, never as a stand-down", func() {
		dir := ginkgo.GinkgoT().TempDir()
		board := &fakeLapseBoard{}
		var message string
		job, _ := newJob(dir, lapsedLine, lapseOwedExitCode, board)
		job.Publish = func(_ context.Context, m string) error { message = m; return nil }
		_, notified, err := job.Tick(ctx)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(notified).To(gomega.Equal("sent"))
		gomega.Expect(message).To(gomega.ContainSubstring("Manager loop lapsed: LAPSED goal--lapsed-goal"))
		gomega.Expect(strings.TrimSpace(message)).ToNot(gomega.BeEmpty())
	})
})
