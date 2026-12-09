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
)

// erroringSleepMarkerReader stands in for an unreadable sweep-gate state dir.
type erroringSleepMarkerReader struct{}

func (erroringSleepMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("state dir unreadable")
}

// fixedSleepMarkerReader returns one sleep instant for every row.
type fixedSleepMarkerReader struct{ sleep *time.Time }

func (r fixedSleepMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return r.sleep, nil
}

// `running` is the positive signal that replaced the stop mark: a row carrying it
// and no live session is reopened, flagged or not. A row that is neither flagged
// nor running never reaches `decision` — the source does not put it in the set —
// so the control entries here are the states `decision` still owns: deferred and
// blocked hold, and a LIVE row is left alone.
var _ = ginkgo.Describe("a running row reopens when no session is live", func() {
	now := time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC)

	ginkgo.DescribeTable("each state",
		func(row FlaggedRow, verdict livenessVerdict, wantOpened bool) {
			reason, refused, skipped := decision(
				row, nil, verdict, now, false, false, false, nil,
			)
			ginkgo.GinkgoWriter.Printf(
				"case=%s reason=%s opened=%t\n", row.Name, reason, !refused && !skipped,
			)
			gomega.Expect(!refused && !skipped).To(gomega.Equal(wantOpened))
		},

		ginkgo.Entry("running task, absent opens",
			FlaggedRow{Kind: "task", Name: "running-task", Running: true, Liveness: "ABSENT"},
			livenessAbsent, true),
		ginkgo.Entry("running goal, absent opens",
			FlaggedRow{Kind: "goal", Name: "running-goal", Running: true, Liveness: "ABSENT"},
			livenessAbsent, true),
		ginkgo.Entry("running topic, absent opens",
			FlaggedRow{Kind: "topic", Name: "running-topic", Running: true, Liveness: "ABSENT"},
			livenessAbsent, true),
		ginkgo.Entry("running task, live is left alone",
			FlaggedRow{Kind: "task", Name: "running-live", Running: true, Liveness: "LIVE"},
			livenessLive, false),
		ginkgo.Entry("running task, deferred holds",
			FlaggedRow{
				Kind: "task", Name: "running-deferred", Running: true,
				Liveness: "ABSENT", Deferred: true,
			},
			livenessAbsent, false),
		ginkgo.Entry("running task, blocked holds",
			FlaggedRow{
				Kind: "task", Name: "running-blocked", Running: true,
				Liveness: "ABSENT", BlockedBy: []string{"[[Blocker]]"},
			},
			livenessAbsent, false),
		ginkgo.Entry("not running, absent still opens (the flagged path)",
			FlaggedRow{Kind: "task", Name: "flagged-absent", Liveness: "ABSENT"},
			livenessAbsent, true),
	)
})

// The tick's own sleep-marker read and its fail-closed branch. Without this,
// dropping the SleepMarkers wiring or swallowing the read error would leave the
// suite green.
var _ = ginkgo.Describe("the tick reads the sleep marker itself and holds when it cannot", func() {
	now := time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC)

	ginkgo.It("holds a row on a future .sleeping marker", func() {
		future := now.Add(24 * time.Hour)
		tick := &FlaggedTick{
			OwnVault:     DaemonVault{Name: "private-personal"},
			SleepMarkers: fixedSleepMarkerReader{sleep: &future},
			Logf:         func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "goal", Name: "slept-goal",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonSleeping))
	})

	ginkgo.It("does not hold a row on a past .sleeping marker", func() {
		past := now.Add(-24 * time.Hour)
		tick := &FlaggedTick{
			OwnVault:     DaemonVault{Name: "private-personal"},
			SleepMarkers: fixedSleepMarkerReader{sleep: &past},
			Logf:         func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "goal", Name: "awake-goal",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(reason).NotTo(gomega.Equal(reasonSleeping))
		gomega.Expect(action).NotTo(gomega.Equal(rowSkipped), reason)
	})

	ginkgo.It("holds a row as broken when the sleep-marker read fails", func() {
		tick := &FlaggedTick{
			OwnVault:     DaemonVault{Name: "private-personal"},
			SleepMarkers: erroringSleepMarkerReader{},
			Logf:         func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "goal", Name: "sleep-unreadable",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonSleepingUnreadable))
		state, _ := ClassifyRowState(RowStateInput{Reason: reason})
		gomega.Expect(state).To(gomega.Equal(RowStateBroken))
	})
})
