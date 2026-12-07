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

// erroringStopMarkerReader stands in for an unreadable sweep-gate state dir.
type erroringStopMarkerReader struct{}

func (erroringStopMarkerReader) StopInstant(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("state dir unreadable")
}

func (erroringStopMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("state dir unreadable")
}

// sleepErroringStopMarkerReader reads a clean `.stopped` but fails on `.sleeping`,
// so the sleep read error branch is reachable on its own.
type sleepErroringStopMarkerReader struct{}

func (sleepErroringStopMarkerReader) StopInstant(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, nil
}

func (sleepErroringStopMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("sleep marker unreadable")
}

// stoppedWithSleepErrorReader returns a holding `.stopped` instant AND fails on
// `.sleeping`, so the "do not read the sleep marker once the stand-down holds"
// guard is reachable on its own.
type stoppedWithSleepErrorReader struct{ at time.Time }

func (r stoppedWithSleepErrorReader) StopInstant(
	context.Context, string, string,
) (*time.Time, error) {
	at := r.at
	return &at, nil
}

func (stoppedWithSleepErrorReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return nil, stderrors.New("sleep marker unreadable")
}

// fixedStopMarkerReader returns one marker instant for every row.
type fixedStopMarkerReader struct {
	at    time.Time
	sleep *time.Time
}

func (r fixedStopMarkerReader) StopInstant(
	context.Context, string, string,
) (*time.Time, error) {
	if r.at.IsZero() {
		return nil, nil
	}
	at := r.at
	return &at, nil
}

func (r fixedStopMarkerReader) SleepUntil(
	context.Context, string, string,
) (*time.Time, error) {
	return r.sleep, nil
}

// The stand-down rule is ordering, not presence: a row the operator stopped is
// reopened only when the operator flagged it again strictly after the stop. The
// table is shaped so the spec's mutation check — swapping the two `After`
// operands — flips `stopped-after-flag` to open and `flag-after-stop` to skip.
var _ = ginkgo.Describe("skips a stopped row only when the stop is newer than the flag", func() {
	now := time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC)

	stamp := func(literal string) *time.Time {
		at, err := time.Parse(time.RFC3339, literal)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return &at
	}

	ginkgo.DescribeTable("each ordering case",
		func(row FlaggedRow, wantOpened bool) {
			reason, refused, skipped := decision(row, nil, livenessLive, now, false, false, false, nil, nil)
			ginkgo.GinkgoWriter.Printf(
				"case=%s reason=%s opened=%t\n", row.Name, reason, !refused && !skipped,
			)
			gomega.Expect(!refused && !skipped).To(gomega.Equal(wantOpened))
			if !wantOpened {
				gomega.Expect(reason).To(gomega.Equal(reasonStopped))
			}
		},
		ginkgo.Entry("stopped-after-flag", FlaggedRow{
			Kind: "task", Name: "stopped-after-flag", Liveness: "ABSENT",
			Stopped:   true,
			StopDate:  stamp("2026-11-24T18:05:33+01:00"),
			FlagSetAt: stamp("2026-11-24T17:10:00+01:00"),
		}, false),
		ginkgo.Entry("flag-after-stop", FlaggedRow{
			Kind: "task", Name: "flag-after-stop", Liveness: "ABSENT",
			Stopped:   true,
			StopDate:  stamp("2026-11-24T18:05:33+01:00"),
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, true),
		ginkgo.Entry("no-stop-date", FlaggedRow{
			Kind: "task", Name: "no-stop-date", Liveness: "ABSENT",
			Stopped:   true,
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, false),
		ginkgo.Entry("unparseable-flag-instant", FlaggedRow{
			Kind: "task", Name: "unparseable-flag-instant", Liveness: "ABSENT",
			Stopped:  true,
			StopDate: stamp("2026-11-24T18:05:33+01:00"),
		}, false),
		ginkgo.Entry("unparseable-stop-date", FlaggedRow{
			Kind: "task", Name: "unparseable-stop-date", Liveness: "ABSENT",
			Stopped:   true,
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, false),
		ginkgo.Entry("not-stopped", FlaggedRow{
			Kind: "task", Name: "not-stopped", Liveness: "ABSENT",
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, true),
		ginkgo.Entry("stopped-false", FlaggedRow{
			Kind: "task", Name: "stopped-false", Liveness: "ABSENT",
			Stopped:   false,
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, true),
		// A goal's stop is served on the list projection, so the row carries
		// Stopped for kind == "goal" too. The rule is kind-agnostic; these two
		// entries are the SC2 reproduction (a stood-down goal is left) and its
		// positive control (a flagged, non-stopped ABSENT goal still opens).
		ginkgo.Entry("goal-stopped-after-flag", FlaggedRow{
			Kind: "goal", Name: "goal-stopped-after-flag", Liveness: "ABSENT",
			Stopped:   true,
			StopDate:  stamp("2026-11-24T18:05:33+01:00"),
			FlagSetAt: stamp("2026-11-24T17:10:00+01:00"),
		}, false),
		ginkgo.Entry("goal-not-stopped", FlaggedRow{
			Kind: "goal", Name: "goal-not-stopped", Liveness: "ABSENT",
			FlagSetAt: stamp("2026-11-24T19:36:58+01:00"),
		}, true),
	)
})

// The marker half of the same rule: a `.stopped` file the page does not carry
// must hold the row exactly as a page `stopped` does, and a flag newer than the
// marker must reopen it. Before this the tick never read the marker, so a row
// with only a leftover marker read `open` here while the open endpoint refused
// it `parked` — the SC2 disagreement.
var _ = ginkgo.Describe("the sweep-gate marker is the same stand-down as the page field", func() {
	now := time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC)

	at := func(literal string) *time.Time {
		parsed, err := time.Parse(time.RFC3339, literal)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return &parsed
	}

	ginkgo.It("holds a row whose marker is newer than its flag", func() {
		reason, refused, skipped := decision(
			FlaggedRow{
				Kind: "goal", Name: "marker-held", Liveness: "ABSENT",
				FlagSetAt: at("2026-11-24T17:10:00+01:00"),
			},
			nil, livenessLive, now, false, false, false,
			at("2026-11-24T18:05:33+01:00"),
			nil,
		)
		gomega.Expect(refused).To(gomega.BeFalse())
		gomega.Expect(skipped).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("reports stopped, not sleeping, when both markers hold", func() {
		reason, refused, skipped := decision(
			FlaggedRow{
				Kind: "goal", Name: "both-held", Liveness: "ABSENT",
				FlagSetAt: at("2026-11-24T17:10:00+01:00"),
			},
			nil, livenessLive, now, false, false, false,
			at("2026-11-24T18:05:33+01:00"),
			at("2026-11-24T19:00:00+01:00"),
		)
		gomega.Expect(refused).To(gomega.BeFalse())
		gomega.Expect(skipped).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("reopens a row whose flag is newer than its marker", func() {
		_, refused, skipped := decision(
			FlaggedRow{
				Kind: "goal", Name: "marker-reopened", Liveness: "ABSENT",
				FlagSetAt: at("2026-11-24T19:36:58+01:00"),
			},
			nil, livenessLive, now, false, false, false,
			at("2026-11-24T18:05:33+01:00"),
			nil,
		)
		gomega.Expect(refused).To(gomega.BeFalse())
		gomega.Expect(skipped).To(gomega.BeFalse())
	})
})

// The tick's own marker read and its fail-closed branch. Without this, dropping
// the StopMarkers wiring or swallowing the read error would leave the suite
// green: the decision-level tests above pass the marker instant directly and
// never exercise classify's read.
var _ = ginkgo.Describe("the tick reads the marker itself and holds when it cannot", func() {
	now := time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC)

	ginkgo.It("holds a row on the marker instant it read", func() {
		tick := &FlaggedTick{
			OwnVault: DaemonVault{Name: "private-personal"},
			StopMarkers: fixedStopMarkerReader{
				at: time.Date(2026, 11, 24, 18, 5, 33, 0, time.UTC),
			},
			Logf: func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "task", Name: "marker-held",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("holds a row on a future .sleeping marker", func() {
		future := now.Add(24 * time.Hour)
		tick := &FlaggedTick{
			OwnVault:    DaemonVault{Name: "private-personal"},
			StopMarkers: fixedStopMarkerReader{sleep: &future},
			Logf:        func(string, ...any) {},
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
			OwnVault:    DaemonVault{Name: "private-personal"},
			StopMarkers: fixedStopMarkerReader{sleep: &past},
			Logf:        func(string, ...any) {},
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

	ginkgo.It("reports stopped, not a sleep read failure, when the stand-down already holds", func() {
		tick := &FlaggedTick{
			OwnVault: DaemonVault{Name: "private-personal"},
			StopMarkers: stoppedWithSleepErrorReader{
				at: time.Date(2026, 11, 24, 18, 5, 33, 0, time.UTC),
			},
			Logf: func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "task", Name: "stopped-and-slept",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})

	ginkgo.It("holds a row as broken when the sleep-marker read fails", func() {
		tick := &FlaggedTick{
			OwnVault:    DaemonVault{Name: "private-personal"},
			StopMarkers: sleepErroringStopMarkerReader{},
			Logf:        func(string, ...any) {},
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

	ginkgo.It("holds a row when the stop-marker read fails", func() {
		tick := &FlaggedTick{
			OwnVault:    DaemonVault{Name: "private-personal"},
			StopMarkers: erroringStopMarkerReader{},
			Logf:        func(string, ...any) {},
		}
		reason, action, _ := tick.classify(
			context.Background(),
			FlaggedRow{
				Vault: "private-personal", Kind: "task", Name: "marker-read-fails",
				Liveness: "ABSENT",
			},
			nil, nil, nil, nil, now, false, taskSessionLiveness{},
		)
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
		gomega.Expect(reason).To(gomega.Equal(reasonStopped))
	})
})
