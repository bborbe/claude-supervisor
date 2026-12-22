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

// The recorded shape of session c8f4b12f-901f-435a-87c9-e7ce9ca9c97b
// (events.jsonl, 2026-12-21/22): the daemon was drained at 23:52:25 with the
// turn still open, the next daemon adopted the child, and the live assistant
// text message at 23:10:37Z followed by the result at 23:10:37.741Z closed a
// turn this daemon never wrote. The fixture carries the same events in the same
// order (message_start, assistant messages, then the live assistant text and
// result), with the session's own text replaced by neutral text.
var _ = ginkgo.Describe("an adopted headless worker's turn", func() {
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
		dir := ginkgo.GinkgoT().TempDir()
		eventsPath = filepath.Join(dir, "events.jsonl")
		replay, err := os.ReadFile(filepath.Join("testdata", "adopted_turn_replay.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(eventsPath, replay, 0o600)).To(gomega.Succeed())
		// An adopted child: adoptedChild builds a child with a zero-value
		// zeroTurnGuard and pendingTurns 0 — no turn this daemon wrote.
		c = &child{
			id:          "sid-adopted",
			pid:         cmd.Process.Pid,
			ctx:         ctx,
			now:         libtime.NewCurrentDateTime(),
			eventsPath:  eventsPath,
			stdin:       &recordWriter{},
			subscribers: map[int]chan Event{},
			tailDone:    make(chan struct{}),
			session: Session{
				ID:    "sid-adopted",
				State: StateStarting,
				Mode:  SpawnModeHeadless,
				Role:  RoleAgent,
			},
			cardRetryDelayValue: 20 * time.Millisecond,
		}
		// fresh=false is the adoption path: the file's existing lines replay as
		// history and only what is appended afterwards is live.
		go c.tail(false)
		ginkgo.DeferCleanup(func() {
			c.procGone.Store(true)
			<-c.tailDone
			_ = cmd.Process.Kill()
			<-exited
		})
	})

	ginkgo.It("counts the live assistant message before the turn closes", func() {
		sink := &syncBuffer{}
		previous := log.Writer()
		log.SetOutput(sink)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })

		// The recorded history on disk at adoption has replayed in full.
		gomega.Eventually(func() int {
			c.mutex.Lock()
			defer c.mutex.Unlock()
			return len(c.events)
		}, "5s").Should(gomega.Equal(4), "the recorded history replayed")

		live, err := os.ReadFile(filepath.Join("testdata", "adopted_turn_live.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = f.Write(live)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(f.Close()).To(gomega.Succeed())

		gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed())
		gomega.Expect(sink.String()).To(gomega.ContainSubstring(
			"turn closed with nothing pending — stopping the session",
		))
		gomega.Expect(sink.String()).NotTo(gomega.ContainSubstring("ZERO assistant turns"))
		// The count itself, not only the message: a relabel of the stop line
		// must not satisfy SC1 while the adopted turn is still counted zero.
		c.mutex.Lock()
		turns := c.zeroTurns.turns()
		c.mutex.Unlock()
		gomega.Expect(turns).To(gomega.Equal(4),
			"3 replayed + 1 live assistant message on the adopted turn")
	})
})

// SC2: the fix must not pass by disabling the zero-turn guard. A turn this
// daemon wrote that closes with no assistant message still re-sends once and
// then stops with the existing ZERO message.
var _ = ginkgo.Describe("a headless worker's turn with no assistant output", func() {
	var (
		ctx        context.Context
		cmd        *exec.Cmd
		c          *child
		exited     chan struct{}
		eventsPath string
		stdin      *recordWriter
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
		dir := ginkgo.GinkgoT().TempDir()
		eventsPath = filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(eventsPath, nil, 0o600)).To(gomega.Succeed())
		stdin = &recordWriter{}
		c = &child{
			id:          "sid-empty",
			pid:         cmd.Process.Pid,
			ctx:         ctx,
			now:         libtime.NewCurrentDateTime(),
			eventsPath:  eventsPath,
			stdin:       stdin,
			subscribers: map[int]chan Event{},
			tailDone:    make(chan struct{}),
			session: Session{
				ID:    "sid-empty",
				State: StateIdle,
				Mode:  SpawnModeHeadless,
				Role:  RoleAgent,
			},
			cardRetryDelayValue: 20 * time.Millisecond,
		}
		gomega.Expect(c.send(ctx, "do the thing")).To(gomega.Succeed())
		go c.tail(true)
		ginkgo.DeferCleanup(func() {
			c.procGone.Store(true)
			<-c.tailDone
			_ = cmd.Process.Kill()
			<-exited
		})
	})

	ginkgo.It("re-sends the turn once and then stops the session", func() {
		sink := &syncBuffer{}
		previous := log.Writer()
		log.SetOutput(sink)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })

		emptyResult := []byte(`{"type":"result","subtype":"success","is_error":false,"num_turns":0}` + "\n")
		appendLine := func() {
			f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o600)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			_, err = f.Write(emptyResult)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(f.Close()).To(gomega.Succeed())
		}

		// First close: no assistant message. The turn is re-sent, not stopped.
		// The opening prompt was the first write to stdin; the retry is the second.
		baseline := stdin.count()
		gomega.Expect(baseline).To(gomega.Equal(1), "the opening prompt was written")
		appendLine()
		gomega.Eventually(stdin.count, "5s").Should(gomega.Equal(baseline + 1))
		gomega.Eventually(sink.String, "5s").Should(gomega.ContainSubstring(
			"turn closed after 0 assistant turns — re-sending the same turn (attempt 1 of 1)",
		))
		gomega.Consistently(exited, 200*time.Millisecond).ShouldNot(gomega.BeClosed())

		// Second close: still no assistant message, and the budget is spent.
		appendLine()
		gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed())
		gomega.Expect(sink.String()).To(gomega.ContainSubstring(
			"turn closed with ZERO assistant turns — stopping the session; " +
				"it produced no output (retry budget spent)",
		))
		gomega.Expect(stdin.count()).To(gomega.Equal(baseline+1), "only the one retry was sent")
	})
})
