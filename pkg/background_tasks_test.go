// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"os/exec"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"
)

var _ = ginkgo.Describe("background task keep", func() {
	var (
		ctx    context.Context
		cmd    *exec.Cmd
		c      *child
		exited chan struct{}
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
		c = &child{
			id:      "sid",
			pid:     cmd.Process.Pid,
			ctx:     ctx,
			now:     libtime.NewCurrentDateTime(),
			session: Session{ID: "sid", State: StateIdle, Mode: SpawnModeHeadless, Role: RoleAgent},
		}
	})
	ginkgo.AfterEach(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	checkTurnEnd := func() {
		c.mutex.Lock()
		c.checkTerminalTask()
		c.mutex.Unlock()
	}
	expectKilled := func() { gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed()) }
	expectAlive := func() { gomega.Consistently(exited, 200*time.Millisecond).ShouldNot(gomega.BeClosed()) }
	captureLog := func() *syncBuffer {
		sink := &syncBuffer{}
		previous := log.Writer()
		log.SetOutput(sink)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })
		return sink
	}
	taskEntry := func(id, taskType string, started time.Time) map[string]any {
		return map[string]any{
			"task_id":    id,
			"task_type":  taskType,
			"start_time": float64(started.UnixMilli()),
		}
	}
	backgroundChanged := func(tasks ...map[string]any) {
		raw := make([]any, 0, len(tasks))
		for _, task := range tasks {
			raw = append(raw, task)
		}
		c.apply(1, map[string]any{
			"type":    "system",
			"subtype": "background_tasks_changed",
			"tasks":   raw,
		}, false)
	}

	// SC1: a turn end while a background agent is still running must keep the
	// worker so the agent's result can reach it.
	ginkgo.It("keeps a headless worker while a background agent is outstanding", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectAlive()
		gomega.Eventually(sink.String, "2s").Should(gomega.And(
			gomega.ContainSubstring("keeping worker — background tasks are running"),
			gomega.Not(gomega.ContainSubstring("stopping the session")),
		))
	})

	// SC2: once the background task list is empty, the turn end still stops the
	// worker as before.
	ginkgo.It("stops a headless worker once the background snapshot is empty", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		backgroundChanged()
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectKilled()
		gomega.Eventually(sink.String, "2s").Should(
			gomega.ContainSubstring("turn closed with nothing pending — stopping the session"),
		)
	})

	// SC2: a task_notification prunes the task from the outstanding set, because
	// a resumed CLI replays the old snapshot without emitting a fresh one.
	ginkgo.It("stops a headless worker after its background task notifies completion", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		c.apply(2, map[string]any{
			"type":    "system",
			"subtype": "task_notification",
			"task_id": "agent-1",
			"status":  "completed",
		}, false)
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectKilled()
		gomega.Eventually(sink.String, "2s").Should(
			gomega.ContainSubstring("turn closed with nothing pending — stopping the session"),
		)
	})

	// SC3: a background task that never reports completion cannot keep the worker
	// alive past the bound — at a turn end after the bound the worker is stopped.
	ginkgo.It("stops a headless worker once the background-task bound has expired", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now().Add(-61*time.Minute)))
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectKilled()
		gomega.Eventually(sink.String, "2s").Should(gomega.And(
			gomega.ContainSubstring("background tasks still running after"),
			gomega.ContainSubstring("stopping the session anyway"),
		))
	})

	// SC3: a hung task that emits no further turn end cannot pin the worker — the
	// keep arms a timer that re-evaluates at the bound and stops the worker.
	ginkgo.It("stops a kept worker when the bound expires with the task still outstanding", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now().Add(-60*time.Minute+150*time.Millisecond)))
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed())
		gomega.Eventually(sink.String, "2s").Should(gomega.And(
			gomega.ContainSubstring("keeping worker — background tasks are running"),
			gomega.ContainSubstring("background tasks still running after"),
		))
	})

	// A resumed CLI replays the previous session's non-empty snapshot and then
	// emits live `unfinished_at_resume` notifications for each task. The replay
	// must not pin the resumed worker until the bound.
	ginkgo.It("clears a replayed background snapshot on resume notifications", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		c.apply(2, map[string]any{
			"type":    "system",
			"subtype": "task_notification",
			"task_id": "agent-1",
			"status":  "stopped",
			"reason":  "unfinished_at_resume",
		}, false)
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectKilled()
		gomega.Eventually(sink.String, "2s").Should(
			gomega.ContainSubstring("turn closed with nothing pending — stopping the session"),
		)
	})

	// An adopted child re-reads the event file from the start: a replayed
	// snapshot is its only evidence of a still-running background task.
	ginkgo.It("keeps an adopted worker from a replayed background snapshot", func() {
		sink := captureLog()
		c.apply(1, map[string]any{
			"type":    "system",
			"subtype": "background_tasks_changed",
			"tasks":   []any{taskEntry("agent-1", "local_agent", time.Now())},
		}, true)
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectAlive()
		gomega.Eventually(sink.String, "2s").Should(
			gomega.ContainSubstring("keeping worker — background tasks are running"),
		)
	})

	// A task_updated patch with a terminal status also prunes the task.
	ginkgo.It("stops a headless worker after its background task is updated to killed", func() {
		sink := captureLog()
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		c.apply(2, map[string]any{
			"type":    "system",
			"subtype": "task_updated",
			"task_id": "agent-1",
			"patch":   map[string]any{"status": "killed"},
		}, false)
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		expectKilled()
		gomega.Eventually(sink.String, "2s").Should(
			gomega.ContainSubstring("turn closed with nothing pending — stopping the session"),
		)
	})

	// An armed bound timer must not outlive the child: it fires into the same
	// SIGKILL path, and the pid may already be reused.
	ginkgo.It("cancels an armed bound timer when the child is reaped", func() {
		backgroundChanged(taskEntry("agent-1", "local_agent", time.Now()))
		c.zeroTurns.closed = &zeroTurn{text: "do the thing", turns: 2}
		checkTurnEnd()
		gomega.Eventually(func() bool {
			c.mutex.Lock()
			defer c.mutex.Unlock()
			return c.backgroundBoundTimer != nil
		}, "2s").Should(gomega.BeTrue())
		c.reap(nil)
		c.mutex.Lock()
		defer c.mutex.Unlock()
		gomega.Expect(c.backgroundBoundTimer).To(gomega.BeNil())
	})
})
