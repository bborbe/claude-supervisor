// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingRunningSetter records the pages it was asked to mark running.
type recordingRunningSetter struct {
	calls []string
	err   error
}

func (r *recordingRunningSetter) SetRunning(
	_ context.Context, kind, vault, name string,
) error {
	r.calls = append(r.calls, vault+"/"+kind+"/"+name)
	return r.err
}

var _ = ginkgo.Describe("the tick sets running on a flagged row that lacks it", func() {
	ctx := context.Background()

	ginkgo.It("writes running on an operator-named row", func() {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{Running: setter, Logf: func(string, ...any) {}}
		tick.ensureRunning(ctx, FlaggedRow{Kind: "task", Vault: "v", Name: "Flagged"})
		gomega.Expect(setter.calls).To(gomega.Equal([]string{"v/task/Flagged"}))
	})

	ginkgo.It("does not write a row that already carries running", func() {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{Running: setter, Logf: func(string, ...any) {}}
		tick.ensureRunning(ctx, FlaggedRow{
			Kind: "task", Vault: "v", Name: "Running", Running: true,
		})
		gomega.Expect(setter.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("does not write an agent-set flag — provenance still gates it", func() {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{Running: setter, Logf: func(string, ...any) {}}
		tick.ensureRunning(ctx, FlaggedRow{
			Kind: "task", Vault: "v", Name: "Agent Set",
			Refused: []string{"agent-set-flag"},
		})
		gomega.Expect(setter.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("logs a write failure and does not panic — the open proceeds", func() {
		setter := &recordingRunningSetter{err: stderrors.New("vault-cli missing")}
		var logged []string
		tick := &FlaggedTick{Running: setter, Logf: func(f string, _ ...any) {
			logged = append(logged, f)
		}}
		gomega.Expect(func() {
			tick.ensureRunning(ctx, FlaggedRow{Kind: "goal", Vault: "v", Name: "Flagged"})
		}).NotTo(gomega.Panic())
		gomega.Expect(setter.calls).To(gomega.HaveLen(1))
		gomega.Expect(logged).NotTo(gomega.BeEmpty())
	})
})
