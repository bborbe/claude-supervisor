// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A slash-command inbox turn produces no model message by design, so it closes
// with zero assistant turns and is exempt from the zero-turn guard. Stopping the
// session after one is the normal end of a headless worker: it must log
// "nothing pending", not the zero-turn failure line — measured 2026-12-22: a
// slash-command delivery at an adopted turn's end stopped the session 3 s after
// the session's assistant text with "ZERO assistant turns".
var _ = ginkgo.Describe("a slash-command turn closing on an adopted worker", func() {
	var (
		ctx        context.Context
		cmd        *exec.Cmd
		c          *child
		exited     chan struct{}
		eventsPath string
	)
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		cmd = exec.Command("sleep", "30")
		gomega.Expect(cmd.Start()).To(gomega.Succeed())
		exited = make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(exited)
		}()
		eventsPath = filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(eventsPath, nil, 0o600)).To(gomega.Succeed())
		c = &child{
			id:          "sid-slash",
			pid:         cmd.Process.Pid,
			ctx:         ctx,
			now:         libtime.NewCurrentDateTime(),
			eventsPath:  eventsPath,
			stdin:       &recordWriter{},
			subscribers: map[int]chan Event{},
			tailDone:    make(chan struct{}),
			session: Session{
				ID:    "sid-slash",
				State: StateIdle,
				Mode:  SpawnModeHeadless,
				Role:  RoleAgent,
			},
			cardRetryDelayValue: 20 * time.Millisecond,
		}
		// The adopted turn the previous daemon left open produced assistant output.
		c.zeroTurns.adopted = &zeroTurn{turns: 4}
		ginkgo.DeferCleanup(func() {
			c.procGone.Store(true)
			_ = cmd.Process.Kill()
			<-exited
		})
	})

	ginkgo.It("stops with nothing pending instead of ZERO assistant turns", func() {
		sink := &syncBuffer{}
		previous := log.Writer()
		log.SetOutput(sink)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })

		// The daemon delivers a queued slash-command inbox item: retry text is
		// empty, so the turn is exempt from the zero-turn guard.
		gomega.Expect(c.sendTurn(ctx, "/reload-plugins", "", nil)).To(gomega.Succeed())

		// The CLI answers the slash command with its synthetic message and a
		// zero-turn result.
		c.apply(1, map[string]any{
			"type":    "assistant",
			"message": map[string]any{"model": syntheticModel},
		}, false)
		c.apply(2, map[string]any{"type": "result", "subtype": "success"}, false)

		gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed())
		gomega.Expect(sink.String()).To(gomega.ContainSubstring(
			"turn closed with nothing pending — stopping the session",
		))
		gomega.Expect(sink.String()).NotTo(gomega.ContainSubstring("ZERO assistant turns"))
	})
})
