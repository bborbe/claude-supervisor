// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// withdrawFixture is one open stalled-worker card and its probes.
type withdrawFixture struct {
	card        OpenCard
	taskStatus  string
	taskErr     error
	live        bool
	liveErr     error
	mtime       *time.Time
	mtimeErr    error
	closed      []string
	recorded    map[string]string
	logs        []string
	postedAt    time.Time
	transcript  time.Time
	statusCalls int
}

func newWithdrawFixture() *withdrawFixture {
	posted := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	return &withdrawFixture{
		card: OpenCard{
			ItemID:     "item-1",
			ProducerID: "stalled-tab:some-task",
			DedupKey:   "stuck-tab:some-task:0",
			Payload:    "STALLED TAB WORKER: Some Task (abcdef12) has made no progress for 2+ sweeps. busy-target. Restart it now? This starts a FRESH session bound to this task.",
			State:      "open",
			CreatedAt:  posted.Format(time.RFC3339),
		},
		taskStatus: "in_progress",
		live:       true,
		postedAt:   posted,
		recorded:   map[string]string{},
	}
}

func (f *withdrawFixture) deps() WithdrawDeps {
	return WithdrawDeps{
		OpenCards: func(context.Context) ([]OpenCard, error) {
			return []OpenCard{f.card}, nil
		},
		Close: func(_ context.Context, itemID string) error {
			f.closed = append(f.closed, itemID)
			return nil
		},
		RecordReason: func(_ context.Context, itemID, reason string) error {
			f.recorded[itemID] = reason
			return nil
		},
		TaskStatus: func(context.Context, string) (string, error) {
			f.statusCalls++
			return f.taskStatus, f.taskErr
		},
		SessionLive: func(context.Context, string) (bool, error) {
			return f.live, f.liveErr
		},
		TranscriptMtime: func(context.Context, string) (*time.Time, error) {
			return f.mtime, f.mtimeErr
		},
		Logf: func(line string) { f.logs = append(f.logs, line) },
	}
}

var _ = ginkgo.Describe("Withdraw", func() {
	ctx := context.Background()

	ginkgo.It("withdraws a card whose task is completed", func() {
		f := newWithdrawFixture()
		f.taskStatus = "completed"

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.Equal([]string{"item-1"}))
		gomega.Expect(f.recorded["item-1"]).To(gomega.Equal(WithdrawTaskCompleted))
	})

	ginkgo.It("withdraws a card whose task is aborted", func() {
		f := newWithdrawFixture()
		f.taskStatus = "aborted"

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.Equal([]string{"item-1"}))
		gomega.Expect(f.recorded["item-1"]).To(gomega.Equal(WithdrawTaskAborted))
	})

	ginkgo.It("withdraws a card whose session is gone from the live registry", func() {
		f := newWithdrawFixture()
		f.live = false

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.Equal([]string{"item-1"}))
		gomega.Expect(f.recorded["item-1"]).To(gomega.Equal(WithdrawSessionGone))
	})

	ginkgo.It("withdraws a card whose worker progressed after the card was posted", func() {
		f := newWithdrawFixture()
		moved := f.postedAt.Add(time.Minute)
		f.mtime = &moved

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.Equal([]string{"item-1"}))
		gomega.Expect(f.recorded["item-1"]).To(gomega.Equal(WithdrawProgressed))
	})

	ginkgo.It("keeps a genuinely stalled live worker's card open", func() {
		f := newWithdrawFixture()
		stale := f.postedAt.Add(-time.Minute)
		f.mtime = &stale

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(f.recorded).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when the task status read fails", func() {
		f := newWithdrawFixture()
		f.taskErr = os.ErrInvalid

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(f.logs, "\n")).To(gomega.ContainSubstring("result=read-error"))
	})

	ginkgo.It("fails closed when the liveness read fails", func() {
		f := newWithdrawFixture()
		f.liveErr = os.ErrInvalid

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(f.logs, "\n")).To(gomega.ContainSubstring("result=read-error"))
	})

	ginkgo.It("fails closed when the transcript mtime read fails", func() {
		f := newWithdrawFixture()
		f.mtimeErr = os.ErrInvalid

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(f.logs, "\n")).To(gomega.ContainSubstring("result=read-error"))
	})

	ginkgo.It("never withdraws an answered card — the operator's answer is still acted on", func() {
		f := newWithdrawFixture()
		f.taskStatus = "completed"
		f.card.AnsweredAt = "2026-12-22T00:05:00Z"

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(f.statusCalls).To(gomega.Equal(0),
			"an answered card is not even probed: the poll path owns it")
	})

	ginkgo.It("leaves cards that are not this producer's stalled-worker cards alone", func() {
		f := newWithdrawFixture()
		f.taskStatus = "completed"
		f.card.DedupKey = "stuck-tab-capped:some-task:2"

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed on a payload it did not compose", func() {
		f := newWithdrawFixture()
		f.taskStatus = "completed"
		f.card.Payload = "something else entirely"

		gomega.Expect(Withdraw(ctx, f.deps())).To(gomega.Succeed())

		gomega.Expect(f.closed).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(f.logs, "\n")).To(gomega.ContainSubstring("probe=payload"))
	})
})

var _ = ginkgo.Describe("parseStalledCardSubject", func() {
	ginkgo.It("reads the task and the 8-char session id from the card payload", func() {
		subject, ok := parseStalledCardSubject(
			"STALLED TAB WORKER: A Task (Name) (ABCDEF12) has made no progress for 2+ sweeps. busy-target. Restart it now? This starts a FRESH session bound to this task.",
		)

		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(subject.Task).To(gomega.Equal("A Task (Name)"))
		gomega.Expect(subject.SessionPrefix).To(gomega.Equal("abcdef12"))
	})

	ginkgo.It("rejects a payload it did not compose", func() {
		_, ok := parseStalledCardSubject("not a stalled card")

		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the stalled-tabs leg's progress re-check and withdrawn card", func() {
	ctx := context.Background()

	// legFixture wires a minimal leg: not held, busy-target refusal, a task page,
	// and a fake child runner for the hold probe and the card store.
	type legFixture struct {
		root        string
		options     Options
		deps        Deps
		asks        []string
		pollOutput  string
		transcript  *time.Time
		transcriptE error
	}

	newLeg := func() *legFixture {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(tasksDir, "Some Task.md"), []byte("---\nstatus: in_progress\n---\n"), 0o600,
		)).To(gomega.Succeed())
		holdsPath := filepath.Join(root, "holds")
		gomega.Expect(os.WriteFile(holdsPath, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())
		askPath := filepath.Join(root, "attention-ask")
		gomega.Expect(os.WriteFile(askPath, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())
		lf := &legFixture{
			root: root,
			options: Options{
				Vault:      root,
				Task:       "Some Task",
				Dir:        tasksDir,
				SessionID:  "abcdef12-0000-0000-0000-000000000000",
				StallCount: 2,
			},
		}
		lf.deps = Deps{
			StateDir: filepath.Join(root, "state"),
			DryRunRefusal: func(context.Context, string) (string, int) {
				return "busy-target\nstatus is busy", 1
			},
			AskPath:  askPath,
			Wrapper:  filepath.Join(root, "claude-wrapper"),
			HoldsCmd: []string{holdsPath},
			Run: func(_ context.Context, name string, args ...string) (string, string, int, error) {
				if name == holdsPath {
					return "", "", 1, nil
				}
				lf.asks = append(lf.asks, strings.Join(args, " "))
				return "ITEM_ID: item-new\nPOLL: claude-wrapper attention-ask poll item-new\n", "", 0, nil
			},
			PollCard: func(context.Context, string) string { return lf.pollOutput },
			TranscriptMtime: func(context.Context, string) (*time.Time, error) {
				return lf.transcript, lf.transcriptE
			},
			SessionLive: func(context.Context, string) (bool, error) {
				return true, nil
			},
			TaskStatus: func(context.Context, string) (string, bool) {
				return "in_progress", true
			},
			Now: func() time.Time { return time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC) },
		}
		return lf
	}

	ginkgo.It("does not card a moving worker — the pre-post progress re-check skips it", func() {
		lf := newLeg()
		moved := lf.deps.Now().Add(-time.Minute)
		lf.transcript = &moved
		var out strings.Builder

		code := Leg(ctx, lf.deps, lf.options, &out)

		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(VerdictSkipped))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("progressing"))
		gomega.Expect(lf.asks).To(gomega.BeEmpty())
	})

	ginkgo.It("still cards a stalled worker whose transcript did not move", func() {
		lf := newLeg()
		stale := lf.deps.Now().Add(-10 * time.Minute)
		lf.transcript = &stale
		var out strings.Builder

		code := Leg(ctx, lf.deps, lf.options, &out)

		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(VerdictCarded))
		gomega.Expect(lf.asks).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not card a row whose task is already completed", func() {
		lf := newLeg()
		stale := lf.deps.Now().Add(-10 * time.Minute)
		lf.transcript = &stale
		lf.deps.TaskStatus = func(context.Context, string) (string, bool) {
			return "completed", true
		}
		var out strings.Builder

		code := Leg(ctx, lf.deps, lf.options, &out)

		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(VerdictSkipped))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("task-ended"))
		gomega.Expect(lf.asks).To(gomega.BeEmpty())
	})

	ginkgo.It("does not card a row whose session is gone from the live registry", func() {
		lf := newLeg()
		stale := lf.deps.Now().Add(-10 * time.Minute)
		lf.transcript = &stale
		lf.deps.SessionLive = func(context.Context, string) (bool, error) { return false, nil }
		var out strings.Builder

		code := Leg(ctx, lf.deps, lf.options, &out)

		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(VerdictSkipped))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("session-gone"))
		gomega.Expect(lf.asks).To(gomega.BeEmpty())
	})

	ginkgo.It("spends a withdrawn card and posts a fresh one instead of polling it forever", func() {
		lf := newLeg()
		stale := lf.deps.Now().Add(-10 * time.Minute)
		lf.transcript = &stale
		lf.pollOutput = "NOT_OPERATOR_ANSWERED: (no answer content recorded; item is closed) -- no answer recorded (state closed)\n"
		// The state carries a card_item the withdrawal pass closed last tick.
		entry := freshState()
		old := "item-old"
		entry.CardItem = &old
		path := statePath(lf.deps, lf.options)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		payload, err := json.Marshal(map[string]any{
			"restarts": 0, "progress_at": nil, "consumed": []string{},
			"declined": false, "declined_at": nil, "escalated": nil, "card_item": old,
		})
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(os.WriteFile(path, payload, 0o600)).To(gomega.Succeed())
		var out strings.Builder

		code := Leg(ctx, lf.deps, lf.options, &out)

		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(VerdictCarded))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("item-new"))
		gomega.Expect(lf.asks).To(gomega.HaveLen(1),
			"the withdrawn card must be spent and a fresh card posted, not re-polled")
	})
})
