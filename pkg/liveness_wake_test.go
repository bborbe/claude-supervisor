// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("manager wake", func() {
	ctx := context.Background()
	const sid = "11111111-2222-4333-8444-555555555555"

	// newWake builds effects whose every branch can be steered, with the happy path as
	// the default.
	newWake := func() (WakeEffects, *[]string) {
		typed := &[]string{}
		return WakeEffects{
			ResolveManager: func(_ context.Context, _, _ string) (string, string, *bool) {
				live := true
				return sid, "goal", &live
			},
			ResolvePane: func(context.Context, string) (string, PaneMiss) { return "pane-1", "" },
			IsHeadless:  func(context.Context, string) bool { return false },
			Guard:       func(context.Context, string, string) string { return "wake-ok" },
			ReadState:   func(context.Context, string, string) string { return "OK" },
			TypeWake: func(_ context.Context, pane, prompt string, _ bool) string {
				*typed = append(*typed, pane+"|"+prompt)
				return "woke"
			},
		}, typed
	}

	ginkgo.It("types the round prompt into the resolved pane", func() {
		fx, typed := newWake()
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.ExitCode).To(gomega.Equal(0))
		// The literal is copied from manager-wake.py's `prompt = f"/supervisor:{branch}-drive
		// --interval {args.interval}m"`, not written from this test's own expectation.
		gomega.Expect(*typed).To(gomega.Equal([]string{
			"pane-1|/supervisor:goal-drive --interval 15m",
		}))
		gomega.Expect(run.Line).To(gomega.Equal("woke session=11111111 live=yes"))
	})

	ginkgo.It("refuses an out-of-range interval instead of typing it", func() {
		// ⚠️ The interval is interpolated into the prompt, so an arbitrary string must
		// never reach a live pane.
		fx, typed := newWake()
		for _, bad := range []string{"0", "1441", "abc", "1.5"} {
			run := RunWake(ctx, "Some Goal", "auto", bad, false, fx)
			gomega.Expect(run.ExitCode).To(gomega.Equal(WakeUsageExit), bad)
			gomega.Expect(run.Line).To(gomega.HavePrefix("USAGE:"))
		}
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("says NO-MANAGER when nothing is registered", func() {
		fx, typed := newWake()
		fx.ResolveManager = func(context.Context, string, string) (string, string, *bool) {
			return "", "", nil
		}
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(
			`NO-MANAGER subject="Some Goal" tier=auto session=- live=no`))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("says NO-MANAGER, not NO-PANE, when every registration is dead", func() {
		// Saying NO-PANE would blame the pane lookup for a missing manager.
		fx, typed := newWake()
		dead := false
		fx.ResolveManager = func(context.Context, string, string) (string, string, *bool) {
			return sid, "goal", &dead
		}
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(
			`NO-MANAGER subject="Some Goal" tier=auto session=11111111 live=no`))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("says HEADLESS for a live manager with no pane", func() {
		// ⚠️ A live headless manager has no pane BY CONSTRUCTION, so this is not a lookup
		// miss — every wake on one was lost under NO-PANE until it was named apart.
		fx, typed := newWake()
		fx.ResolvePane = func(context.Context, string) (string, PaneMiss) {
			return "", PaneMissNoTTY
		}
		fx.IsHeadless = func(context.Context, string) bool { return true }
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(`HEADLESS subject="Some Goal" session=11111111 live=yes`))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a live manager running as a background (bg) session", func() {
		// ⚠️ A bg session holds a pty from the harness's bg-pty-host, not a WezTerm pane,
		// so the pane wake can never reach it. Refused by name rather than left as a
		// NO-PANE lookup miss.
		fx, typed := newWake()
		fx.ResolvePane = func(context.Context, string) (string, PaneMiss) {
			return "", PaneMissTTYNotAPanePrefix + "ttys019"
		}
		fx.IsBackgroundSession = func(context.Context, string) bool { return true }
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(
			`REFUSED reason=bg-session subject="Some Goal" session=11111111 live=yes`))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("names the reason when the pane lookup misses a live manager", func() {
		fx, _ := newWake()
		fx.ResolvePane = func(context.Context, string) (string, PaneMiss) {
			return "", PaneMissWeztermUnreadable
		}
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(
			`NO-PANE reason=wezterm-unreadable subject="Some Goal" session=11111111 live=yes`))
	})

	ginkgo.It("types nothing when the hold guard refuses", func() {
		// The hold check runs FIRST: an unchanged tick types nothing.
		fx, typed := newWake()
		fx.Guard = func(context.Context, string, string) string { return "hold-unchanged" }
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal(
			"SKIP hold-unchanged pane=pane-1 session=11111111 live=yes"))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})

	ginkgo.It("reports unknown liveness rather than claiming the manager is alive", func() {
		// The registry unreadable is not death: the wake proceeds on recency and the pane
		// lookup is the gate.
		fx, typed := newWake()
		fx.ResolveManager = func(context.Context, string, string) (string, string, *bool) {
			return sid, "goal", nil
		}
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.Equal("woke session=11111111 live=unknown"))
		gomega.Expect(*typed).To(gomega.HaveLen(1))
	})

	ginkgo.It("reads kind: bg from the session registry record", func() {
		dir, err := os.MkdirTemp("", "sessions-*")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
		bg := `{"pid":91644,"sessionId":"` + sid + `","kind":"bg"}`
		interactive := `{"pid":52848,"sessionId":"22222222-3333-4444-8555-666666666666","kind":"interactive"}`
		gomega.Expect(os.WriteFile(dir+"/91644.json", []byte(bg), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(dir+"/52848.json", []byte(interactive), 0o600)).To(gomega.Succeed())
		read := NewBackgroundSessionReader(dir)
		gomega.Expect(read(ctx, sid)).To(gomega.BeTrue())
		gomega.Expect(read(ctx, "22222222-3333-4444-8555-666666666666")).To(gomega.BeFalse())
		gomega.Expect(read(ctx, "33333333-3333-4444-8555-666666666666")).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an unexpected branch", func() {
		fx, typed := newWake()
		fx.ResolveManager = func(context.Context, string, string) (string, string, *bool) {
			live := true
			return sid, "theme", &live
		}
		run := RunWake(ctx, "Some Goal", "auto", "15", false, fx)
		gomega.Expect(run.Line).To(gomega.HavePrefix(`NO-MANAGER subject="Some Goal" (unexpected branch "theme")`))
		gomega.Expect(*typed).To(gomega.BeEmpty())
	})
})
