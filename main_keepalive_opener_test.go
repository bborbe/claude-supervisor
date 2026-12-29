// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fakeOpenExecutor records which caller mode the surface used, and answers with a
// fixed verdict list.
type fakeOpenExecutor struct {
	requestCalls int
	tickCalls    int
	verdicts     []pkg.OpenVerdict
}

func (f *fakeOpenExecutor) OpenRequest(
	context.Context, []pkg.OpenRow, string,
) []pkg.OpenVerdict {
	f.requestCalls++
	return f.verdicts
}

func (f *fakeOpenExecutor) OpenTick(context.Context, []pkg.OpenRow) []pkg.OpenVerdict {
	f.tickCalls++
	return f.verdicts
}

type fakeVaultLister struct{}

func (fakeVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "private-personal", Path: "/vaults/private-personal"}}, nil
}

var _ = ginkgo.Describe("keepaliveOpener", func() {
	ctx := context.Background()
	row := pkg.OpenRow{Kind: pkg.OpenKindTask, Vault: "private-personal", Name: "Some Task"}

	surfaceWith := func(executor pkg.OpenExecutor) *pkg.OpenSurface {
		return &pkg.OpenSurface{Executor: executor, Vaults: fakeVaultLister{}}
	}

	// ⚠️ THE LEAD-2 REGRESSION. The daemon has no caller session, and the request
	// path refuses an empty caller with `no-caller-session` — so every keep-alive
	// open was refused while the procedure still logged `resumed`.
	ginkgo.It("opens in TICK mode, never request mode", func() {
		executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
			Kind:      pkg.OpenKindTask,
			Branch:    pkg.OpenBranchResume,
			SessionID: "s1",
		}}}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(executor.tickCalls).To(gomega.Equal(1))
		gomega.Expect(executor.requestCalls).To(gomega.BeZero())
	})

	// A refusal is answered in the body, not as an error. Returning nil here is what
	// wrote `resumed` for a refused open.
	ginkgo.It("returns an OpenRefusedError carrying the refusal reason", func() {
		executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
			Kind:    pkg.OpenKindTask,
			Reason:  pkg.OpenReasonParked,
			Message: "has a .stopped marker",
		}}}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.HaveOccurred())
		reason, refused := pkg.AsOpenRefused(err)
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(pkg.OpenReasonParked))
	})

	// An empty verdict list must not read as success: "no refusal" is not "opened".
	ginkgo.It("errors when the surface returns no verdict for the one row", func() {
		executor := &fakeOpenExecutor{}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("returns nil for a resume verdict naming its session", func() {
		executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
			Kind:      pkg.OpenKindTask,
			Branch:    pkg.OpenBranchResume,
			SessionID: "s1",
		}}}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
	})

	ginkgo.It("accepts a create verdict naming its new session", func() {
		executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
			Kind:      pkg.OpenKindTask,
			Branch:    pkg.OpenBranchCreate,
			SessionID: "s2",
		}}}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
	})

	// ⚠️ "Not refused" is not "opened". A `live` verdict carries no Reason and starts
	// nothing; treating it as success is how `resumed` gets logged for a row that
	// never got a session.
	ginkgo.DescribeTable("refuses a verdict that starts no session",
		func(branch string) {
			executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
				Kind:   pkg.OpenKindTask,
				Branch: branch,
			}}}

			err := keepaliveOpener(surfaceWith(executor))(ctx, row)

			gomega.Expect(err).To(gomega.HaveOccurred())
			reason, refused := pkg.AsOpenRefused(err)
			gomega.Expect(refused).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal("not-opened-" + branch))
		},
		ginkgo.Entry("live", pkg.OpenBranchLive),
		ginkgo.Entry("jump", pkg.OpenBranchJump),
		ginkgo.Entry("yours", pkg.OpenBranchYours),
	)

	ginkgo.It("refuses a resume verdict that names no session", func() {
		executor := &fakeOpenExecutor{verdicts: []pkg.OpenVerdict{{
			Kind:   pkg.OpenKindTask,
			Branch: pkg.OpenBranchResume,
		}}}

		err := keepaliveOpener(surfaceWith(executor))(ctx, row)

		gomega.Expect(err).To(gomega.HaveOccurred())
		reason, refused := pkg.AsOpenRefused(err)
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("not-opened-no-session"))
	})
})

var _ = ginkgo.Describe("newRestartDeferralDrain", func() {
	ctx := context.Background()

	ginkgo.DescribeTable("restarts only a subject that is not finished",
		func(status string, restarts int) {
			previous := newTopicKeepaliveDecide
			ginkgo.DeferCleanup(func() { newTopicKeepaliveDecide = previous })
			newTopicKeepaliveDecide = func(string, string, string, string) *pkg.TopicKeepaliveDecider {
				return &pkg.TopicKeepaliveDecider{
					Row: func(context.Context) (pkg.VaultAPIRow, bool, string, error) {
						return pkg.VaultAPIRow{Title: "Some Topic", Status: status}, true, "", nil
					},
				}
			}
			now := libtime.NewCurrentDateTime()
			store := pkg.NewPendingRecordDir(ginkgo.GinkgoT().TempDir())
			gomega.Expect(store.Add(ctx, pkg.PendingRecord{
				SessionID: "s1", Vault: "/vaults/v1", Task: "Some Topic", Branch: "topic",
				Kind: pkg.PendingKindRestartDeferral, CreatedAt: now.Now().Time(),
			})).To(gomega.Succeed())
			acted := 0
			act := func(context.Context, string, pkg.LapsedManagerDecision) error {
				acted++
				return nil
			}

			err := newRestartDeferralDrain(act, store, now, func(string) {})(ctx)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(acted).To(gomega.Equal(restarts))
			records, listErr := store.List(ctx)
			gomega.Expect(listErr).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(records).To(gomega.BeEmpty())
		},
		ginkgo.Entry("completed", "completed", 0),
		ginkgo.Entry("aborted", "aborted", 0),
		ginkgo.Entry("in_progress", "in_progress", 1),
	)
})
