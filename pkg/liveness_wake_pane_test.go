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

var _ = ginkgo.Describe("wake pane lookup", func() {
	ctx := context.Background()

	// newLookup builds effects with a resolvable pane as the default.
	newLookup := func() (PaneLookupEffects, *int) {
		sleeps := 0
		return PaneLookupEffects{
			PaneList: func(context.Context) []PaneInfo {
				return []PaneInfo{{PaneID: "pane-1", TTYName: "/dev/ttys004"}}
			},
			RegistryRecords: func(context.Context, string) []int { return []int{4242} },
			PIDTTY:          func(context.Context, int) (string, bool) { return "ttys004", true },
			Sleep:           func(context.Context, time.Duration) { sleeps++ },
		}, &sleeps
	}

	ginkgo.It("joins registry pid -> tty -> pane", func() {
		fx, sleeps := newLookup()
		pane, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(pane).To(gomega.Equal("pane-1"))
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(*sleeps).To(gomega.Equal(0))
	})

	ginkgo.It("reports wezterm-unreadable when the pane list fails", func() {
		fx, _ := newLookup()
		fx.PaneList = func(context.Context) []PaneInfo { return nil }
		pane, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(pane).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal(PaneMissWeztermUnreadable))
	})

	ginkgo.It("reports no-registry-entry when no record carries the id", func() {
		fx, _ := newLookup()
		fx.RegistryRecords = func(context.Context, string) []int { return nil }
		_, reason := FindPane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissNoRegistryEntry))
	})

	ginkgo.It("reports tty-unreadable only when EVERY pid read failed", func() {
		fx, _ := newLookup()
		fx.RegistryRecords = func(context.Context, string) []int { return []int{1, 2} }
		fx.PIDTTY = func(context.Context, int) (string, bool) { return "", false }
		_, reason := FindPane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissTTYUnreadable))
	})

	ginkgo.It("reports no-tty when the reads succeeded but the pids hold no terminal", func() {
		fx, _ := newLookup()
		fx.PIDTTY = func(context.Context, int) (string, bool) { return "", true }
		_, reason := FindPane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissNoTTY))
	})

	ginkgo.It("names the tty when it matches no pane", func() {
		fx, _ := newLookup()
		fx.PaneList = func(context.Context) []PaneInfo {
			return []PaneInfo{{PaneID: "pane-9", TTYName: "/dev/ttys099"}}
		}
		_, reason := FindPane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissTTYNotAPanePrefix + "ttys004"))
	})

	ginkgo.It("retries a TRANSIENT miss and succeeds", func() {
		// ⚠️ Measured 2026-11-16: 20 NO-PANE results over 24 h, every one
		// `wezterm-unreadable`, while wakes minutes either side succeeded — the read
		// fails per call, flakily.
		fx, sleeps := newLookup()
		calls := 0
		fx.PaneList = func(context.Context) []PaneInfo {
			calls++
			if calls < 3 {
				return nil
			}
			return []PaneInfo{{PaneID: "pane-1", TTYName: "/dev/ttys004"}}
		}
		pane, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(pane).To(gomega.Equal("pane-1"))
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(*sleeps).To(gomega.Equal(2))
	})

	ginkgo.It("does NOT retry a standing miss", func() {
		// A tty that matches no pane is a fact about the session, not a flake.
		fx, sleeps := newLookup()
		fx.PaneList = func(context.Context) []PaneInfo { return []PaneInfo{} }
		_, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.HavePrefix(PaneMissTTYNotAPanePrefix))
		gomega.Expect(*sleeps).To(gomega.Equal(0))
	})

	ginkgo.It("gives up after the attempt budget", func() {
		fx, sleeps := newLookup()
		fx.PaneList = func(context.Context) []PaneInfo { return nil }
		_, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissWeztermUnreadable))
		gomega.Expect(*sleeps).To(gomega.Equal(PaneAttempts - 1))
	})
})
