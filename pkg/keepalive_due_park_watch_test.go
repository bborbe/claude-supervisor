// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// dueTasks builds due tasks whose parked member sessions are proven not-live —
// the ordinary fixture shape, since only `no` authorises a resume.
func dueTasks(names ...string) []DueParkTask {
	out := make([]DueParkTask, 0, len(names))
	for _, name := range names {
		out = append(out, DueParkTask{Task: name, Live: ParkLiveNo})
	}
	return out
}

var _ = ginkgo.Describe("DueParkWatchProcedure", func() {
	ctx := context.Background()

	fixture := func(tasks []string) (*DueParkWatchProcedure, *[]string) {
		resumed := &[]string{}
		return &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks(tasks...), nil },
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}, resumed
	}

	// indexOf builds a one-run subject index over the given rows. The procedure
	// reads status and blockers from it, so a test states the vault's answer once
	// instead of faking two readers.
	indexOf := func(rows ...VaultAPIRow) func(context.Context) (DueParkIndex, error) {
		return func(context.Context) (DueParkIndex, error) {
			return DueParkIndex{TaskRows: rows, GoalStatus: map[string]string{}}, nil
		}
	}
	// statusOf builds a one-run index in which every named task carries one status
	// and no blockers.
	statusOf := func(statuses map[string]string) func(context.Context) (DueParkIndex, error) {
		rows := make([]VaultAPIRow, 0, len(statuses))
		for title, status := range statuses {
			rows = append(rows, VaultAPIRow{Title: title, Status: status})
		}
		return indexOf(rows...)
	}

	ginkgo.It("resumes the task whose watch is due", func() {
		procedure, resumed := fixture([]string{"p1"})

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "p1",
			Count:     1,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"p1"}))
	})

	ginkgo.It("reports none when no watch is due", func() {
		procedure, resumed := fixture(nil)

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultNone))
		gomega.Expect(*resumed).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a due watch that names no task", func() {
		procedure, resumed := fixture([]string{""})

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(*resumed).To(gomega.BeEmpty())
	})

	// ⚠️ The live-session churn: a watch whose parked session is already live
	// must not be resumed. `live: yes` skips with reason=live, the dead watch
	// still resumes in the same tick, and the skip consumes no resume budget.
	ginkgo.It("skips a live watch and resumes the dead one in the same tick", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{
					{Task: "live-task", Live: ParkLiveYes},
					{Task: "dead-task", Live: ParkLiveNo},
				}, nil
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "dead-task",
			Count:     1,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"dead-task"}))
	})

	ginkgo.It("reports reason=live when the only due task is live", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{Task: "live-task", Live: ParkLiveYes}}, nil
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume a live watch")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultSkipped,
			SessionID: "live-task",
			Reason:    "live",
		}))
	})

	ginkgo.It("re-parks a detached dtach session's live watch with reason=detached", func() {
		reparked := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task: "detached-task",
					Live: ParkLiveYes,
					Watches: []DueParkWatchRef{
						{Slug: "watch-a", Session: "sid-detached"},
					},
				}}, nil
			},
			Repark: func(_ context.Context, slug, _, _ string) error {
				*reparked = append(*reparked, slug)
				return nil
			},
			Detached: func(_ context.Context, sessionIDs []string) map[string]bool {
				out := map[string]bool{}
				for _, sessionID := range sessionIDs {
					if sessionID == "sid-detached" {
						out[sessionID] = true
					}
				}
				return out
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume a detached watch")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultSkipped,
			SessionID: "detached-task",
			Reason:    "detached",
			Reparked:  []string{"watch-a"},
		}))
		gomega.Expect(*reparked).To(gomega.Equal([]string{"watch-a"}))
	})

	ginkgo.It("asks the Detached seam once per run with every live watch session", func() {
		calls := 0
		var asked []string
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{
					{
						Task: "live-task",
						Live: ParkLiveYes,
						Watches: []DueParkWatchRef{
							{Slug: "watch-a", Session: "sid-a"},
							{Slug: "watch-b", Session: "sid-b"},
						},
					},
					{
						Task:    "dead-task",
						Live:    ParkLiveNo,
						Watches: []DueParkWatchRef{{Slug: "watch-c", Session: "sid-c"}},
					},
				}, nil
			},
			Detached: func(_ context.Context, sessionIDs []string) map[string]bool {
				calls++
				asked = append(asked, sessionIDs...)
				return map[string]bool{}
			},
			Resume: func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(calls).To(gomega.Equal(1))
		gomega.Expect(asked).To(gomega.ConsistOf("sid-a", "sid-b"))
	})

	ginkgo.It("skips an unknown-liveness watch with its own reason, never as live=no", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{Task: "unknown-task", Live: ParkLiveUnknown}}, nil
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume an unknown-liveness watch")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultSkipped,
			SessionID: "unknown-task",
			Reason:    "live-unknown",
		}))
		gomega.Expect(effect.Reason).NotTo(gomega.ContainSubstring("=no"))
	})

	ginkgo.It("skips an absent liveness word rather than resuming it", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{Task: "absent-task"}}, nil
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume a watch with no liveness word")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultSkipped))
		gomega.Expect(effect.Reason).To(gomega.Equal("live-unknown"))
	})

	// ⚠️ The defect this procedure exists to fix: a gated head-of-line task must
	// not stall the leg. `DueTasks` is sorted, so without the skip the same blocked
	// task would be first on every tick and nothing would ever resume.
	ginkgo.It("skips a gated task and resumes the next due one", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("gated", "free"), nil },
			Index: indexOf(
				VaultAPIRow{Title: "gated", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
				VaultAPIRow{Title: "Blocker A", Status: "in_progress"},
				VaultAPIRow{Title: "free", Status: "in_progress"},
			),
			Release: func(context.Context, string) error { return nil },
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "free",
			Count:     1,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"free"}))
	})
	ginkgo.It("reports the first blocked skip with its blockers when every task is gated", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return dueTasks("gated-a", "gated-b"), nil
			},
			Index: indexOf(
				VaultAPIRow{Title: "gated-a", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
				VaultAPIRow{Title: "Blocker A", Status: "in_progress"},
				VaultAPIRow{Title: "gated-b", Status: "in_progress", BlockedBy: []string{"[[Blocker B]]"}},
				VaultAPIRow{Title: "Blocker B", Status: "in_progress"},
			),
			Release: func(context.Context, string) error { return nil },
			Resume:  func(context.Context, string) error { return nil },
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultSkipped,
			SessionID: "gated-a",
			Reason:    "blocked",
			Blockers:  []string{"Blocker A"},
		}))
	})

	ginkgo.It("resumes a row whose blockers have all resolved", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("freed"), nil },
			Index: indexOf(
				VaultAPIRow{Title: "freed", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
				VaultAPIRow{Title: "Blocker A", Status: "completed"},
			),
			Release: func(context.Context, string) error { return nil },
			Resume:  func(context.Context, string) error { return nil },
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
	})

	ginkgo.It("surfaces a blocker read failure rather than resuming or skipping", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("p1"), nil },
			Index: func(context.Context) (DueParkIndex, error) {
				return DueParkIndex{}, errors.New(ctx, "vault-api unavailable")
			},
			Resume: func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("surfaces a watch read failure rather than reporting a quiet tick", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return nil, errors.New(ctx, "watch store unreadable")
			},
			Resume: func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("surfaces a resume failure rather than reporting a resume", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("p1"), nil },
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "spawn refused")
			},
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	// ⚠️ SC2/SC3: a terminal-task watch at the head must not stall the leg. On
	// 319db9f the refused resume returned the whole effect and the eligible watch
	// was never reached (0 resumes). With the status seam wired, the terminal watch
	// is released and the eligible one resumes (1).
	ginkgo.It("releases a terminal-task watch and resumes the eligible one after it", func() {
		resumed := &[]string{}
		released := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return dueTasks("terminal", "eligible"), nil
			},
			Index: statusOf(map[string]string{"terminal": "completed", "eligible": "in_progress"}),
			Release: func(_ context.Context, task string) error {
				*released = append(*released, task)
				return nil
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "eligible",
			Count:     1,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"eligible"}))
		gomega.Expect(*released).To(gomega.Equal([]string{"terminal"}))
	})

	ginkgo.It("reports released when every due task is terminal", func() {
		released := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return dueTasks("done", "gone"), nil
			},
			Index: statusOf(map[string]string{"done": "completed", "gone": "completed"}),
			Release: func(_ context.Context, task string) error {
				*released = append(*released, task)
				return nil
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume a terminal task")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultReleased,
			SessionID: "done",
			Reason:    "terminal-task",
		}))
		gomega.Expect(*released).To(gomega.Equal([]string{"done", "gone"}))
	})

	ginkgo.It("treats hold as terminal and releases the watch", func() {
		released := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("held"), nil },
			Index:    statusOf(map[string]string{"held": "hold"}),
			Release: func(_ context.Context, task string) error {
				*released = append(*released, task)
				return nil
			},
			Resume: func(context.Context, string) error {
				return errors.New(ctx, "must not resume a held task")
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultReleased))
		gomega.Expect(*released).To(gomega.Equal([]string{"held"}))
	})

	ginkgo.It("surfaces a status read failure rather than releasing or resuming", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("p1"), nil },
			Index: func(context.Context) (DueParkIndex, error) {
				return DueParkIndex{}, errors.New(ctx, "vault-api unavailable")
			},
			Release: func(context.Context, string) error { return nil },
			Resume:  func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a status source with no release action", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("p1"), nil },
			Index:    statusOf(map[string]string{"p1": "in_progress"}),
			Resume:   func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("continues past a release failure and resumes the eligible task", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return dueTasks("terminal", "eligible"), nil
			},
			Index: statusOf(map[string]string{"terminal": "completed", "eligible": "in_progress"}),
			Release: func(context.Context, string) error {
				return errors.New(ctx, "park-event release failed")
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"eligible"}))
	})

	ginkgo.It("continues past a refused resume (parked task) and resumes the eligible task", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return dueTasks("parked", "eligible"), nil
			},
			Index:   statusOf(map[string]string{"parked": "in_progress", "eligible": "in_progress"}),
			Release: func(context.Context, string) error { return nil },
			Resume: func(_ context.Context, task string) error {
				if task == "parked" {
					return errors.New(ctx, `open refused: parked — "parked" is parked: defer_date 2026-12-10T17:55:00+01:00`)
				}
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"eligible"}))
	})

	ginkgo.It("surfaces a refused resume when no task resumes", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("parked"), nil },
			Index:    statusOf(map[string]string{"parked": "in_progress"}),
			Release:  func(context.Context, string) error { return nil },
			Resume:   func(context.Context, string) error { return errors.New(ctx, "open refused: parked") },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("surfaces a release failure when no task resumes", func() {
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("terminal"), nil },
			Index:    statusOf(map[string]string{"terminal": "completed"}),
			Release:  func(context.Context, string) error { return errors.New(ctx, "park-event release failed") },
			Resume:   func(context.Context, string) error { return nil },
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("treats aborted as terminal", func() {
		released := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks("gone"), nil },
			Index:    statusOf(map[string]string{"gone": "aborted"}),
			Release: func(_ context.Context, task string) error {
				*released = append(*released, task)
				return nil
			},
			Resume: func(context.Context, string) error { return nil },
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultReleased))
		gomega.Expect(*released).To(gomega.Equal([]string{"gone"}))
	})

	ginkgo.DescribeTable("refuses a procedure wired without a collaborator",
		func(procedure *DueParkWatchProcedure) {
			_, err := procedure.Run(ctx)
			gomega.Expect(err).To(gomega.HaveOccurred())
		},
		ginkgo.Entry("no watch source", &DueParkWatchProcedure{
			Resume: func(context.Context, string) error { return nil },
		}),
		ginkgo.Entry("no resume action", &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return nil, nil },
		}),
	)
})

// ⚠️ The drain budget is the whole point of this change: one resume per tick
// cannot drain a standing backlog, and an unbounded batch is what the bound's
// own reason forbids. These cases pin the gate at the threshold and the batch
// size, and the effect's Count is what the tick's line carries.
var _ = ginkgo.Describe("resumeBudget", func() {
	ginkgo.DescribeTable("gates the batch on the due depth",
		func(depth, want int) {
			gomega.Expect(resumeBudget(depth)).To(gomega.Equal(want))
		},
		ginkgo.Entry("empty queue", 0, 1),
		ginkgo.Entry("one below the threshold", 9, 1),
		ginkgo.Entry("exactly at the threshold", 10, 3),
		ginkgo.Entry("a standing backlog", 62, 3),
	)
})

var _ = ginkgo.Describe("DueParkWatchProcedure drain budget", func() {
	ctx := context.Background()

	tasks := func(n int) []string {
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, fmt.Sprintf("t%d", i))
		}
		return out
	}

	ginkgo.It("resumes one watch below the drain threshold", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks(tasks(9)...), nil },
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "t0",
			Count:     1,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"t0"}))
	})

	ginkgo.It("resumes the drain batch at the drain threshold", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks(tasks(10)...), nil },
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "t0",
			Count:     3,
		}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"t0", "t1", "t2"}))
	})

	ginkgo.It("stops at the batch on a standing backlog rather than firing it all", func() {
		resumed := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks(tasks(62)...), nil },
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(effect.Count).To(gomega.Equal(3))
		gomega.Expect(*resumed).To(gomega.HaveLen(3))
	})

	ginkgo.It("releases every terminal watch and still resumes the batch", func() {
		resumed := &[]string{}
		released := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return dueTasks(tasks(12)...), nil },
			Index: func(context.Context) (DueParkIndex, error) {
				return DueParkIndex{
					TaskRows: []VaultAPIRow{
						{Title: "t0", Status: "completed"},
						{Title: "t1", Status: "completed"},
						{Title: "t2", Status: "in_progress"},
						{Title: "t3", Status: "in_progress"},
						{Title: "t4", Status: "in_progress"},
					},
					GoalStatus: map[string]string{},
				}, nil
			},
			Release: func(_ context.Context, task string) error {
				*released = append(*released, task)
				return nil
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(effect.Count).To(gomega.Equal(3))
		gomega.Expect(*released).To(gomega.Equal([]string{"t0", "t1"}))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"t2", "t3", "t4"}))
	})
})

// ⚠️ SC3a's flip for `due-park-watch`. This procedure is not a `cmd/` — the
// installed binary answers `unknown subcommand "due-park-watch"` — so the flip is
// pinned on the tick's own line rather than by breaking a probe, `make install`
// and restarting the live daemon. `Resume` is required by Run, so a no-op is
// wired; the assertion is about the LINE, not the act.
var _ = ginkgo.Describe("due-park-watch predicate flip", func() {
	ctx := context.Background()

	tickLine := func(due func(context.Context) ([]DueParkTask, error)) string {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&DueParkWatchProcedure{
				DueTasks: due,
				Resume:   func(context.Context, string) error { return nil },
			}},
			Logf: func(line string) { lines = append(lines, line) },
		}
		job.TickAndLog(ctx)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		return lines[0]
	}

	ginkgo.It("writes result=none when no watch is due", func() {
		line := tickLine(func(context.Context) ([]DueParkTask, error) { return nil, nil })

		gomega.Expect(line).To(gomega.Equal("job=keepalive action=due-park-watch result=none"))
	})

	ginkgo.It("flips to result=error when the predicate is broken", func() {
		line := tickLine(func(context.Context) ([]DueParkTask, error) { return nil, os.ErrInvalid })

		gomega.Expect(line).To(gomega.HavePrefix("job=keepalive action=due-park-watch result=error"))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("result=skipped"))
	})
})
