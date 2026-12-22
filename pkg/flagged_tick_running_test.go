// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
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

// The stand-down rung: an explicit `running: false` holds the row, `running: true`
// opens it, and a row with NO `running` key still opens — the last case is what a
// naive `!row.Running` hold would break, since an absent field decodes to false.
var _ = ginkgo.Describe("the tick's stand-down rung", func() {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	decide := func(row FlaggedRow) (string, bool) {
		reason, refused, skipped := decision(row, nil, livenessAbsent, now, false, false, false, nil, RowModeUnknown)
		gomega.Expect(refused).To(gomega.BeFalse())
		return reason, skipped
	}

	// A Stop is not durable for an operator-flagged row: the stop writers set
	// `running: false` and leave the flag alone, so the flag still says the row
	// should be alive. `ensureRunning` re-marks it and the row opens.
	ginkgo.It("reopens an operator-flagged row carrying an explicit running: false", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "task", Name: "stopped", Liveness: "ABSENT", Flag: true,
			Running: false, RunningSet: true,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	// The other half of the distinction: a stopped row whose flag is not the
	// operator's is refused by the provenance rung, so it stays closed.
	ginkgo.It("still refuses a stopped row whose flag is not the operator's", func() {
		reason, refused, skipped := decision(FlaggedRow{
			Kind: "task", Name: "agent-set", Liveness: "ABSENT",
			Running: false, RunningSet: true,
			Refused: []string{RefusalAgentSetFlag},
		}, nil, livenessAbsent, now, false, false, false, nil, RowModeUnknown)
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(skipped).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal(RefusalAgentSetFlag))
	})

	ginkgo.It("opens an explicit running: true", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "task", Name: "running", Liveness: "ABSENT",
			Running: true, RunningSet: true,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	ginkgo.It("opens a row with NO running key at all", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "task", Name: "never-marked", Liveness: "ABSENT",
			Running: false, RunningSet: false,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	// SC3: goals and topics take the same path. A goal or topic carrying
	// `running: false` under the operator's flag reopens, exactly as a task does.
	ginkgo.It("reopens an operator-flagged goal carrying an explicit running: false", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "goal", Name: "stopped-goal", Liveness: "ABSENT", Flag: true,
			Running: false, RunningSet: true,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	ginkgo.It("opens a goal with NO running key at all", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "goal", Name: "fresh-goal", Liveness: "ABSENT",
			Running: false, RunningSet: false,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	ginkgo.It("reopens an operator-flagged topic carrying an explicit running: false", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "topic", Name: "stopped-topic", Liveness: "ABSENT", Flag: true,
			Running: false, RunningSet: true,
		})
		gomega.Expect(skipped).To(gomega.BeFalse(), reason)
	})

	// The stop writers set `running: false`; reading that as "leave alone" is what
	// made a stopped flagged row unreopenable. The field is re-marked before the
	// open, so the page says what is true afterwards.
	ginkgo.It("ensureRunning re-marks an explicit running: false", func() {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{Running: setter, Logf: func(string, ...any) {}}
		tick.ensureRunning(context.Background(), FlaggedRow{
			Kind: "task", Vault: "v", Name: "Stopped", Flag: true,
			Running: false, RunningSet: true,
		})
		gomega.Expect(setter.calls).To(gomega.Equal([]string{"v/task/Stopped"}))
	})

	// SC3: a `defer_date` in the future outranks the flag, so a stopped row that is
	// also dated forward stays closed — the fix does not widen past the stop case.
	ginkgo.It("holds a deferred row carrying an explicit running: false", func() {
		reason, skipped := decide(FlaggedRow{
			Kind: "task", Name: "deferred-stopped", Liveness: "ABSENT", Flag: true,
			Running: false, RunningSet: true, Deferred: true,
		})
		gomega.Expect(skipped).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("deferred"))
	})

	// SC3: `status: hold` never reaches `decision` at all — `reportable` excludes it
	// before the per-tick row budget is spent.
	ginkgo.It("never reports a status: hold row, so decision cannot reopen it", func() {
		gomega.Expect(reportable(sweepgate.Task{Status: "hold"})).To(gomega.BeFalse())
		gomega.Expect(reportable(sweepgate.Task{Status: "in_progress"})).To(gomega.BeTrue())
	})

	ginkgo.It("ensureRunning still writes a row with NO running key", func() {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{Running: setter, Logf: func(string, ...any) {}}
		tick.ensureRunning(context.Background(), FlaggedRow{Kind: "task", Vault: "v", Name: "NeverMarked"})
		gomega.Expect(setter.calls).To(gomega.Equal([]string{"v/task/NeverMarked"}))
	})
})
