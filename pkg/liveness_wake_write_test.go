// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("wake pane write", func() {
	ctx := context.Background()
	const prompt = "/supervisor:goal-drive --interval 15m"

	// scripted returns each screen in turn, repeating the last once exhausted.
	scripted := func(screens ...string) func(context.Context, string) string {
		index := 0
		return func(context.Context, string) string {
			if index >= len(screens) {
				return screens[len(screens)-1]
			}
			screen := screens[index]
			index++
			return screen
		}
	}

	// newWrite builds effects with a clean send as the default.
	newWrite := func(screens ...string) (WakeWriteEffects, *[]string) {
		sent := &[]string{}
		return WakeWriteEffects{
			SendText: func(_ context.Context, _ string, payload string) (bool, string) {
				*sent = append(*sent, payload)
				return true, ""
			},
			PaneText: scripted(screens...),
			Sleep:    func(context.Context, time.Duration) {},
		}, sent
	}

	ginkgo.It("types nothing on a dry run and says what it would type", func() {
		fx, sent := newWrite()
		out := TypeWake(ctx, "pane-1", prompt, true, fx)
		gomega.Expect(out).To(gomega.Equal(
			"WOULD-WAKE pane=pane-1 prompt='/supervisor:goal-drive --interval 15m'"))
		gomega.Expect(*sent).To(gomega.BeEmpty())
	})

	ginkgo.It("reports WOKEN when the composer cleared and the prompt is visible", func() {
		// A CLEAN send: the composer is already empty and the prompt is in the pane, so
		// the first read confirms it and no re-press is needed.
		fx, sent := newWrite("❯ \n" + prompt + "\n")
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.Equal(
			"WOKEN pane=pane-1 prompt='/supervisor:goal-drive --interval 15m'"))
		gomega.Expect(*sent).To(gomega.HaveLen(1))
		gomega.Expect((*sent)[0]).To(gomega.Equal(prompt + "\r"))
	})

	ginkgo.It("RE-PRESSES a swallowed Enter and still reports WOKEN", func() {
		// ⚠️ Our text still sitting in the composer is a swallowed Enter, not a success.
		fx, sent := newWrite(
			"❯ "+prompt+"\n",   // attempt 0: still there
			"❯ \n"+prompt+"\n", // attempt 1: cleared and visible
		)
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.HavePrefix("WOKEN"))
		gomega.Expect(*sent).To(gomega.HaveLen(2))
		gomega.Expect((*sent)[1]).To(gomega.Equal("\r"),
			"the re-press sends a bare carriage return")
	})

	ginkgo.It("reports FAILED when every attempt's Enter is swallowed", func() {
		fx, sent := newWrite("❯ " + prompt + "\n")
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.Equal(
			"FAILED pane=pane-1 prompt='/supervisor:goal-drive --interval 15m' — the Enter was swallowed"))
		gomega.Expect(*sent).To(gomega.HaveLen(WakeWriteAttempts))
	})

	ginkgo.It("never claims success over text this send did not write", func() {
		fx, _ := newWrite("❯ some other draft\n")
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.HavePrefix("UNVERIFIED"))
		gomega.Expect(out).To(gomega.ContainSubstring("composer holds text this send did not write"))
	})

	ginkgo.It("names a queued prompt as a success", func() {
		fx, _ := newWrite("❯ queued message — press up to edit queued\n")
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.HaveSuffix("(queued)"))
		gomega.Expect(out).To(gomega.HavePrefix("WOKEN"))
	})

	ginkgo.It("reports WAKE-FAILED when the send itself fails", func() {
		fx, _ := newWrite()
		fx.SendText = func(context.Context, string, string) (bool, string) {
			return false, "wezterm exited 1"
		}
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.Equal("WAKE-FAILED pane=pane-1 wezterm exited 1"))
	})

	ginkgo.It("reports UNVERIFIED when the composer never clears and never holds ours", func() {
		fx, _ := newWrite("no composer here\n")
		out := TypeWake(ctx, "pane-1", prompt, false, fx)
		gomega.Expect(out).To(gomega.ContainSubstring("the submit could not be confirmed"))
	})

	ginkgo.Describe("ComposerLine", func() {
		ginkgo.It("takes the LAST line carrying the glyph", func() {
			line, found := ComposerLine("❯ first\n  │ ❯ second\n")
			gomega.Expect(found).To(gomega.BeTrue())
			gomega.Expect(line).To(gomega.Equal("❯ second"))
		})

		ginkgo.It("reports nothing when no line carries the glyph", func() {
			_, found := ComposerLine("plain output\n")
			gomega.Expect(found).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("pyRepr", func() {
		ginkgo.It("single-quotes like Python, where %q would double-quote", func() {
			gomega.Expect(pyRepr("/supervisor:goal-drive")).To(gomega.Equal(
				"'/supervisor:goal-drive'"))
		})

		ginkgo.It("switches to double quotes when the value holds a single quote", func() {
			gomega.Expect(pyRepr("it's here")).To(gomega.Equal(`"it's here"`))
		})
	})
})
