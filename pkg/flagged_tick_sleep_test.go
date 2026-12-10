// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixedSleepMarkerReader returns one sleep instant for every row.
type fixedSleepMarkerReader struct {
	sleep *time.Time
}

func (r fixedSleepMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return r.sleep, nil
}

// erroringSleepMarkerReader stands in for an unreadable sweep-gate state dir.
type erroringSleepMarkerReader struct{}

func (erroringSleepMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("state dir unreadable")
}

// fixedStopMarkerReader reports one `.stopped` marker for every row.
type fixedStopMarkerReader struct{ at *time.Time }

func (r fixedStopMarkerReader) Stop(context.Context, string, string) (StopMarker, bool, error) {
	if r.at == nil {
		return StopMarker{}, false, nil
	}
	return StopMarker{File: "goal--some-goal.stopped", Instant: r.at.Format(time.RFC3339)}, true, nil
}

// The goal/topic fallback: with no `running` presence bit for those kinds, the
// legacy marker is still their hold — and a task must never read it.
var _ = ginkgo.Describe("the goal/topic stop fallback", func() {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	at := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)

	tick := func() *FlaggedTick {
		return &FlaggedTick{
			OwnVault:    DaemonVault{Name: "private-personal"},
			StopMarkers: fixedStopMarkerReader{at: &at},
			Logf:        func(string, ...any) {},
		}
	}

	ginkgo.It("holds a goal on the legacy marker", func() {
		reason, action, _ := tick().classify(
			context.Background(),
			FlaggedRow{Vault: "private-personal", Kind: "goal", Name: "stopped-goal", Liveness: "ABSENT"},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("holds a topic on the legacy marker", func() {
		reason, action, _ := tick().classify(
			context.Background(),
			FlaggedRow{Vault: "private-personal", Kind: "topic", Name: "stopped-topic", Liveness: "ABSENT"},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("a task never reads the legacy marker", func() {
		reason, action, _ := tick().classify(
			context.Background(),
			FlaggedRow{Vault: "private-personal", Kind: "task", Name: "some-task", Liveness: "ABSENT"},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).NotTo(gomega.Equal(rowSkipped), reason)
	})
})
var _ = ginkgo.Describe("the tick reads the sleep marker and holds when it cannot", func() {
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

	ginkgo.It("ignores a planted legacy .stopped marker", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "goal--slept-goal.stopped"),
			[]byte("2026-11-24T18:05:33+0100"), 0o600,
		)).To(gomega.Succeed())
		tick := &FlaggedTick{
			OwnVault:     DaemonVault{Name: "private-personal"},
			SleepMarkers: NewSweepGateSleepMarkerReader(dir, fixedNow(now)),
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
