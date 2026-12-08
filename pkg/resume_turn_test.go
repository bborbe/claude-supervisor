// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The resume path re-reads the previous session's whole events.jsonl. Those
// replayed events belong to a daemon that is gone, and counting them against the
// turn this daemon just wrote is what made a genuine zero-turn close read as a
// healthy one — so the retry never fired and the child was stopped before the
// caller's prompt was read. Measured 2026-12-08, `01c7124a` and `971afd3e`.
var _ = ginkgo.Describe("resume turn bookkeeping", func() {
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
			id:          "sid",
			pid:         cmd.Process.Pid,
			ctx:         ctx,
			now:         libtime.NewCurrentDateTime(),
			stdin:       &recordWriter{},
			subscribers: map[int]chan Event{},
			session: Session{
				ID:    "sid",
				State: StateIdle,
				Mode:  SpawnModeHeadless,
				Role:  RoleAgent,
			},
			cardRetryDelayValue: 20 * time.Millisecond,
		}
		// Open the turn the daemon would write on a resume.
		gomega.Expect(c.send(ctx, "do the thing")).To(gomega.Succeed())
	})
	ginkgo.AfterEach(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	assistantEvent := func(model string) map[string]any {
		return map[string]any{
			"type":    "assistant",
			"message": map[string]any{"model": model, "content": []any{}},
		}
	}
	zeroResult := func() map[string]any {
		return map[string]any{"type": "result", "subtype": "success", "num_turns": float64(0)}
	}
	resumeNotification := func() map[string]any {
		return map[string]any{
			"type":    "system",
			"subtype": "task_notification",
			"reason":  resumeNotificationReason,
		}
	}
	state := func() (pending int, assistant int) {
		c.mutex.Lock()
		defer c.mutex.Unlock()
		return c.pendingTurns, c.zeroTurns.turns()
	}

	ginkgo.It("does not count a replayed assistant message against the open turn", func() {
		c.apply(1, assistantEvent("m"), true)
		pending, assistant := state()
		gomega.Expect(pending).To(gomega.Equal(1), "the daemon's turn stays open")
		gomega.Expect(assistant).To(gomega.Equal(0), "replayed history is not this turn's output")
	})

	ginkgo.It("does not close the daemon's turn on a replayed result", func() {
		c.apply(1, zeroResult(), true)
		pending, _ := state()
		gomega.Expect(pending).To(gomega.Equal(1))
		gomega.Eventually(exited, 200*time.Millisecond).ShouldNot(gomega.BeClosed())
	})

	ginkgo.It("keeps the child alive through a live resume-notification turn", func() {
		c.apply(1, resumeNotification(), false)
		c.apply(2, zeroResult(), false)
		pending, _ := state()
		gomega.Expect(pending).To(gomega.Equal(1), "the caller's prompt turn is still pending")
		gomega.Consistently(exited, 200*time.Millisecond).ShouldNot(gomega.BeClosed())
	})

	ginkgo.It("stops the child when the prompt's own turn ends with output", func() {
		c.apply(1, resumeNotification(), false)
		c.apply(2, zeroResult(), false)
		c.apply(3, assistantEvent("m"), false)
		c.apply(4, map[string]any{
			"type": "result", "subtype": "success", "num_turns": float64(1),
		}, false)
		gomega.Eventually(exited, 5*time.Second).Should(gomega.BeClosed())
	})
})

// The resume verdict must not report success for a child that exited before
// acting. A blanket "always fail" would be wrong too, so the surviving case is
// asserted alongside it.
var _ = ginkgo.Describe("awaitOpeningTurn", func() {
	session := func(state State, assistant int, notification bool) *Session {
		return &Session{
			ID:                 "sid",
			State:              state,
			AssistantTurns:     assistant,
			ResumeNotification: notification,
		}
	}

	ginkgo.It("reports a failure naming the notification when the child exits before acting", func() {
		err := awaitOpeningTurn(
			context.Background(),
			"sid",
			func(context.Context, string) (*Session, error) {
				return session(StateExited, 0, true), nil
			},
			time.Second,
			time.Millisecond,
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
		var resumeErr *ResumeError
		gomega.Expect(stderrors.As(err, &resumeErr)).To(gomega.BeTrue())
		gomega.Expect(resumeErr.Code).To(gomega.Equal(ResumeCodeExitedBeforeTurn))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("unfinished_at_resume"))
	})

	ginkgo.It("does not name a notification that was never seen", func() {
		err := awaitOpeningTurn(
			context.Background(),
			"sid",
			func(context.Context, string) (*Session, error) {
				return session(StateExited, 0, false), nil
			},
			time.Second,
			time.Millisecond,
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).NotTo(gomega.ContainSubstring("unfinished_at_resume"))
	})

	// Known-positive control: a resume that produced an assistant turn is a
	// success, so an "always fail" change cannot pass this fixture.
	ginkgo.It("returns success when the child acted before exiting", func() {
		err := awaitOpeningTurn(
			context.Background(),
			"sid",
			func(context.Context, string) (*Session, error) {
				return session(StateExited, 1, true), nil
			},
			time.Second,
			time.Millisecond,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("returns success while the child is still alive", func() {
		err := awaitOpeningTurn(
			context.Background(),
			"sid",
			func(context.Context, string) (*Session, error) {
				return session(StateIdle, 0, false), nil
			},
			30*time.Millisecond,
			time.Millisecond,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})
})

// A child this daemon SIGKILLs never runs Claude Code's own registry cleanup, so
// its pid-keyed row stays and reads `busy` forever.
var _ = ginkgo.Describe("RemoveStaleRow", func() {
	var dir string
	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
	})
	writeRow := func(pid int, sessionID string) string {
		path := filepath.Join(dir, strconv.Itoa(pid)+".json")
		body := `{"pid":` + strconv.Itoa(pid) + `,"sessionId":"` + sessionID +
			`","status":"busy"}`
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("removes a dead pid's matching row", func() {
		// A pid that cannot be alive: 0 is rejected, so use a very large one and
		// assert only the file operation, not liveness.
		path := writeRow(999999, "sid")
		gomega.Expect(RemoveStaleRow(context.Background(), dir, "sid", 999999)).
			To(gomega.Succeed())
		_, err := os.Stat(path)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("leaves a row that names a different session", func() {
		path := writeRow(999999, "other")
		gomega.Expect(RemoveStaleRow(context.Background(), dir, "sid", 999999)).
			To(gomega.Succeed())
		_, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	// Known-positive control: a live pid's row is not ours to delete, so a
	// "never write a row" change cannot pass this fixture either.
	ginkgo.It("leaves a live pid's row in place", func() {
		pid := os.Getpid()
		path := writeRow(pid, "sid")
		gomega.Expect(RemoveStaleRow(context.Background(), dir, "sid", pid)).
			To(gomega.Succeed())
		_, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})
})
