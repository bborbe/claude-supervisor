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
		gomega.Expect(string(reason)).To(gomega.HavePrefix(string(PaneMissTTYNotAPanePrefix)))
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

var _ = ginkgo.Describe("wake pane lookup — dtach chain", func() {
	ctx := context.Background()

	// dtachLookup resolves the claude pid 10350 (tty ttys037) against the pane
	// on ttys036, the dtach attach client's tty — the direct join misses.
	dtachLookup := func(snap DtachSnapshot) PaneLookupEffects {
		return PaneLookupEffects{
			PaneList: func(context.Context) []PaneInfo {
				return []PaneInfo{{PaneID: "pane-1", TTYName: "/dev/ttys036"}}
			},
			RegistryRecords: func(context.Context, string) []int { return []int{10350} },
			PIDTTY:          func(context.Context, int) (string, bool) { return "ttys037", true },
			DtachSnapshot:   func(context.Context) (DtachSnapshot, bool) { return snap, true },
			Sleep:           func(context.Context, time.Duration) {},
		}
	}

	ginkgo.It("resolves a dtach-wrapped session through the attach client's tty", func() {
		pane, reason := ResolvePane(ctx, "sid", dtachLookup(ParseDtachProcs(dtachPSFixture)))
		gomega.Expect(pane).To(gomega.Equal("pane-1"))
		gomega.Expect(reason).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a detached dtach session with its own reason", func() {
		detached := ParseDtachProcs(
			"10349 10340 ?? dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch\n" +
				"10350 10349 ttys037 claude --resume x\n")
		pane, reason := FindPane(ctx, "sid", dtachLookup(detached))
		gomega.Expect(pane).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal(PaneMissDetached))
	})

	ginkgo.It("does not retry a detached miss as transient", func() {
		detached := ParseDtachProcs(
			"10349 10340 ?? dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch\n" +
				"10350 10349 ttys037 claude --resume x\n")
		sleeps := 0
		fx := dtachLookup(detached)
		fx.Sleep = func(context.Context, time.Duration) { sleeps++ }
		_, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(reason).To(gomega.Equal(PaneMissDetached))
		gomega.Expect(sleeps).To(gomega.Equal(0))
	})

	ginkgo.It("maps a failed dtach snapshot read to tty-unreadable and retries", func() {
		sleeps := 0
		fx := dtachLookup(nil)
		fx.DtachSnapshot = func(context.Context) (DtachSnapshot, bool) { return nil, false }
		fx.Sleep = func(context.Context, time.Duration) { sleeps++ }
		pane, reason := ResolvePane(ctx, "sid", fx)
		gomega.Expect(pane).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal(PaneMissTTYUnreadable))
		gomega.Expect(sleeps).To(gomega.Equal(PaneAttempts - 1))
	})
})
