// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeModeLiveness answers a live session's actual mode and lets a spec change
// it after a successful switch, the way the registry entrypoint changes.
type fakeModeLiveness struct {
	mode  RowMode
	err   error
	calls int
}

func (f *fakeModeLiveness) ActualMode(
	_ context.Context, _, _, _ string,
) (RowMode, error) {
	f.calls++
	return f.mode, f.err
}

// recordingRestarter records every restart the tick performs and answers the
// queued errors in order before succeeding.
type recordingRestarter struct {
	calls []restartSessionArgs
	errs  []error
}

func (r *recordingRestarter) RestartSession(_ context.Context, args json.RawMessage) ([]byte, error) {
	var body restartSessionArgs
	_ = json.Unmarshal(args, &body)
	r.calls = append(r.calls, body)
	if len(r.errs) > 0 {
		err := r.errs[0]
		r.errs = r.errs[1:]
		if err != nil {
			return nil, err
		}
	}
	return []byte("resumed session in " + body.Mode), nil
}

// fakeWantedMode answers the page re-read a mode switch runs: the mode the page
// wants now and whether the page still asks for a switch. It also carries the
// WantedRowConfirmer half so it can sit in FlaggedTick.WantedRows.
type fakeWantedMode struct {
	mode         RowMode
	switchWanted bool
	err          error
	calls        int
	actual       []RowMode
}

func (f *fakeWantedMode) ConfirmWanted(context.Context, FlaggedRow) (bool, error) {
	return f.switchWanted, f.err
}

func (f *fakeWantedMode) ConfirmWantedMode(
	_ context.Context, _ FlaggedRow, actualMode RowMode,
) (RowMode, bool, error) {
	f.calls++
	f.actual = append(f.actual, actualMode)
	return f.mode, f.switchWanted, f.err
}

var _ = ginkgo.Describe("the tick carries the wanted and actual mode", func() {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)

	liveRow := func(mode string) FlaggedRow {
		return FlaggedRow{
			Kind:       "task",
			Vault:      "private-personal",
			Name:       "A Mode Switch Row",
			Role:       "human",
			Mode:       mode,
			SessionID:  "s-mode",
			Liveness:   "LIVE",
			Running:    true,
			RunningSet: true,
		}
	}

	newModeTick := func(row FlaggedRow, restarter Restarter, liveness ReconcileModeLiveness, lines *[]string) *FlaggedTick {
		return &FlaggedTick{
			Source:       staticSource{rows: []FlaggedRow{row}},
			Reopener:     &recordingReopener{},
			Caps:         &recordingCaps{},
			Restarter:    restarter,
			ModeLiveness: liveness,
			OwnVault:     DaemonVault{Name: "private-personal"},
			Now:          fixedNow(now),
			Logf: func(format string, args ...any) {
				if lines != nil {
					*lines = append(*lines, fmt.Sprintf(format, args...))
				}
			},
			Home:   ginkgo.GinkgoT().TempDir(),
			Getenv: func(string) string { return "" },
		}
	}

	ginkgo.Describe("decision", func() {
		ginkgo.It("decides a switch when the wanted mode differs from the actual mode", func() {
			reason, refused, skipped := decision(
				liveRow(SpawnModeInteractive), nil, livenessLive, now,
				false, false, false, nil, RowModeHeadless,
			)
			gomega.Expect(refused).To(gomega.BeFalse())
			gomega.Expect(skipped).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonModeSwitch))
		})

		ginkgo.It("leaves a live row alone when the modes already agree", func() {
			reason, _, skipped := decision(
				liveRow(SpawnModeInteractive), nil, livenessLive, now,
				false, false, false, nil, RowModeInteractive,
			)
			gomega.Expect(skipped).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonNotAbsent))
		})

		ginkgo.It("leaves a live row alone when the actual mode is unknown", func() {
			reason, _, skipped := decision(
				liveRow(SpawnModeInteractive), nil, livenessLive, now,
				false, false, false, nil, RowModeUnknown,
			)
			gomega.Expect(skipped).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonNotAbsent))
		})
	})

	ginkgo.It("switches a live row whose nudge was dropped: page wants interactive, session runs headless", func() {
		var lines []string
		restarter := &recordingRestarter{}
		liveness := &fakeModeLiveness{mode: RowModeHeadless}
		row := liveRow(SpawnModeInteractive)
		tick := newModeTick(row, restarter, liveness, &lines)

		result := tick.tickFromRows(ctx, []FlaggedRow{row})

		gomega.Expect(restarter.calls).To(gomega.HaveLen(1))
		gomega.Expect(restarter.calls[0].SessionID).To(gomega.Equal("s-mode"))
		gomega.Expect(restarter.calls[0].Mode).To(gomega.Equal(SpawnModeInteractive))
		gomega.Expect(restarter.calls[0].Reason).To(gomega.Equal("mode-switch"))
		gomega.Expect(restarter.calls[0].OperatorNamed).To(gomega.BeTrue())
		gomega.Expect(restarter.calls[0].Prompt).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonModeSwitch))
		gomega.Expect(result.Opened).To(gomega.BeEmpty())
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("flagged-tick mode-switch"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=headless"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=switched"))
	})

	ginkgo.It("carries the work-on prompt when the switch goes to headless", func() {
		restarter := &recordingRestarter{}
		row := liveRow(SpawnModeHeadless)
		tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeInteractive}, nil)

		tick.tickFromRows(ctx, []FlaggedRow{row})

		gomega.Expect(restarter.calls).To(gomega.HaveLen(1))
		gomega.Expect(restarter.calls[0].Mode).To(gomega.Equal(SpawnModeHeadless))
		gomega.Expect(restarter.calls[0].Prompt).To(gomega.Equal(`/vault-cli:work-on-task "A Mode Switch Row"`))
	})

	ginkgo.It("retries a busy-refused switch on the next tick and succeeds once the turn ends", func() {
		var lines []string
		restarter := &recordingRestarter{
			errs: []error{stderrors.New("busy-target: session s-mode is busy with 1 pending turn(s), not idle")},
		}
		liveness := &fakeModeLiveness{mode: RowModeHeadless}
		row := liveRow(SpawnModeInteractive)
		tick := newModeTick(row, restarter, liveness, &lines)

		first := tick.tickFromRows(ctx, []FlaggedRow{row})
		gomega.Expect(first.Skipped).To(gomega.ContainElement(
			row.Key() + ": " + reasonModeSwitchRefused + ":busy-target",
		))
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=headless"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:busy-target"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("detail="))

		// The turn ended: the same row still runs headless, the page still wants
		// interactive, and the retry succeeds.
		liveness.mode = RowModeHeadless
		second := tick.tickFromRows(ctx, []FlaggedRow{row})
		gomega.Expect(restarter.calls).To(gomega.HaveLen(2))
		gomega.Expect(restarter.calls[1].Mode).To(gomega.Equal(SpawnModeInteractive))
		gomega.Expect(second.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonModeSwitch))
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("result=switched"))
	})

	ginkgo.It("switches nothing when the modes already agree", func() {
		restarter := &recordingRestarter{}
		row := liveRow(SpawnModeInteractive)
		tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeInteractive}, nil)

		result := tick.tickFromRows(ctx, []FlaggedRow{row})

		gomega.Expect(restarter.calls).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonNotAbsent))
	})

	ginkgo.It("switches nothing when the actual mode cannot be read", func() {
		restarter := &recordingRestarter{}
		row := liveRow(SpawnModeInteractive)
		tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeUnknown}, nil)

		result := tick.tickFromRows(ctx, []FlaggedRow{row})

		gomega.Expect(restarter.calls).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonNotAbsent))
	})

	ginkgo.Describe("the page is re-read before a switch", func() {
		ginkgo.It("performs no switch when the cached row names the old mode and the page reads the new one", func() {
			var lines []string
			restarter := &recordingRestarter{}
			row := liveRow(SpawnModeHeadless) // the cached list row still names the old mode
			tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeInteractive}, &lines)
			confirmer := &fakeWantedMode{mode: RowModeInteractive, switchWanted: false}
			tick.WantedRows = confirmer

			result := tick.tickFromRows(ctx, []FlaggedRow{row})

			gomega.Expect(confirmer.calls).To(gomega.Equal(1))
			gomega.Expect(confirmer.actual).To(gomega.Equal([]RowMode{RowModeInteractive}))
			gomega.Expect(restarter.calls).To(gomega.BeEmpty())
			gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonPageChanged))
			gomega.Expect(result.Opened).To(gomega.BeEmpty())
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("flagged-tick mode-switch"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=interactive"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=skipped:page-changed"))
		})

		ginkgo.It("switches to the page's wanted mode when the page still wants the switch", func() {
			var lines []string
			restarter := &recordingRestarter{}
			row := liveRow(SpawnModeInteractive)
			tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeHeadless}, &lines)
			tick.WantedRows = &fakeWantedMode{mode: RowModeInteractive, switchWanted: true}

			result := tick.tickFromRows(ctx, []FlaggedRow{row})

			gomega.Expect(restarter.calls).To(gomega.HaveLen(1))
			gomega.Expect(restarter.calls[0].Mode).To(gomega.Equal(SpawnModeInteractive))
			gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonModeSwitch))
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=headless"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=switched"))
		})

		ginkgo.It("switches nothing when the page no longer asks for a session", func() {
			var lines []string
			restarter := &recordingRestarter{}
			row := liveRow(SpawnModeInteractive)
			tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeHeadless}, &lines)
			tick.WantedRows = &fakeWantedMode{mode: RowModeInteractive, switchWanted: false}

			result := tick.tickFromRows(ctx, []FlaggedRow{row})

			gomega.Expect(restarter.calls).To(gomega.BeEmpty())
			gomega.Expect(result.Skipped).To(gomega.ContainElement(row.Key() + ": " + reasonPageChanged))
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=skipped:page-changed"))
		})

		ginkgo.It("refuses the switch when the page cannot be read", func() {
			var lines []string
			restarter := &recordingRestarter{}
			row := liveRow(SpawnModeInteractive)
			tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeHeadless}, &lines)
			tick.WantedRows = &fakeWantedMode{err: stderrors.New("vault-cli failed")}

			result := tick.tickFromRows(ctx, []FlaggedRow{row})

			gomega.Expect(restarter.calls).To(gomega.BeEmpty())
			gomega.Expect(result.Skipped).To(gomega.ContainElement(
				row.Key() + ": " + reasonModeSwitchRefused + ":page-unreadable",
			))
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=headless"))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:page-unreadable"))
		})
	})

	ginkgo.It("does not switch on the read-only openable path", func() {
		restarter := &recordingRestarter{}
		row := liveRow(SpawnModeInteractive)
		tick := newModeTick(row, restarter, &fakeModeLiveness{mode: RowModeHeadless}, nil)
		recent := map[string]time.Time{}
		dead := map[string]struct{}{}
		childLive := map[string]bool{}
		capsCheck := newCapsCheckMemo(tick.Caps).check

		reason, action, _, _ := tick.gateRow(
			ctx, row, recent, dead, childLive, nil, now, "", 0, true,
			taskSessionLiveness{}, capsCheck,
		)

		gomega.Expect(restarter.calls).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal(reasonModeSwitch))
		gomega.Expect(action).To(gomega.Equal(rowSkipped))
	})
})
