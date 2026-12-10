// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// stopScripts records every script argv and answers by script file name.
type stopScripts struct {
	calls   [][]string
	results map[string]pkg.ScriptResult
}

func (s *stopScripts) RunScript(
	_ context.Context,
	name string,
	args ...string,
) (pkg.ScriptResult, error) {
	s.calls = append(s.calls, append([]string{name}, args...))
	if result, ok := s.results[filepath.Base(args[0])]; ok {
		return result, nil
	}
	return pkg.ScriptResult{Stdout: "stopped\t/x"}, nil
}

func (s *stopScripts) RunScriptWithStdin(
	ctx context.Context,
	_ string,
	name string,
	args ...string,
) (pkg.ScriptResult, error) {
	return s.RunScript(ctx, name, args...)
}

// stopVaultCLI records every vault-cli argv and answers the session read.
type stopVaultCLI struct {
	calls     [][]string
	sessionID string
	getErr    error
	setErr    error
}

func (v *stopVaultCLI) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	v.calls = append(v.calls, append([]string{name}, args...))
	switch {
	case containsArg(args, "get"):
		if v.getErr != nil {
			return nil, v.getErr
		}
		return []byte(v.sessionID + "\n"), nil
	case containsArg(args, "set"):
		return nil, v.setErr
	}
	return nil, nil
}

// ctxCloser runs a hook with the context the stop hands the closer.
type ctxCloser struct {
	hook func(ctx context.Context)
}

func (c *ctxCloser) Close(ctx context.Context, _ string) (string, string, error) {
	c.hook(ctx)
	return "", "", nil
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

var _ = Describe("Stopper", func() {
	var (
		ctx     context.Context
		scripts *stopScripts
		vault   *stopVaultCLI
		closer  *fakeCloser
		stopper *managerfleet.Stopper
	)

	BeforeEach(func() {
		ctx = context.Background()
		scripts = &stopScripts{results: map[string]pkg.ScriptResult{}}
		vault = &stopVaultCLI{}
		closer = &fakeCloser{}
		stopper = &managerfleet.Stopper{
			Driver:     &managerfleet.Driver{},
			Scripts:    scripts,
			Python:     "python3",
			ScriptsDir: "/sup/scripts",
			VaultCLI:   vault,
			Closer:     closer,
		}
	})

	serve := func(body string) (managerfleet.StopResult, error) {
		out, err := stopper.Serve(ctx, []byte(body))
		if err != nil {
			return managerfleet.StopResult{}, err
		}
		var result managerfleet.StopResult
		Expect(json.Unmarshal(out, &result)).To(Succeed())
		return result, nil
	}

	stepNames := func(result managerfleet.StopResult) []string {
		names := make([]string, 0, len(result.Steps))
		for _, step := range result.Steps {
			names = append(names, step.Step)
		}
		return names
	}

	It("stops a task and closes its live session", func() {
		vault.sessionID = "sid-1"
		result, err := serve(`{"vault":"v","kind":"task","name":"My Task"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(result.SessionID).To(Equal("sid-1"))
		Expect(closer.closed).To(Equal([]string{"sid-1"}))
		Expect(stepNames(result)).To(Equal([]string{
			managerfleet.StopStepReadSession, managerfleet.StopStepMarker,
			managerfleet.StopStepTaskStanddown, managerfleet.StopStepClearFlag,
			managerfleet.StopStepClose,
		}))
		for _, step := range result.Steps {
			Expect(step.OK).To(BeTrue(), step.Step)
		}
		Expect(scripts.calls).To(Equal([][]string{
			{"python3", "/sup/scripts/manager-liveness.py", "--stop",
				"--subject=My Task", "--branch=task"},
			{"python3", "/sup/scripts/task-standdown.py", "--subject=My Task", "--vault=v"},
		}))
		Expect(vault.calls).To(Equal([][]string{
			{"vault-cli", "--vault", "v", "task", "get", "--", "My Task", "claude_session_id"},
			{"vault-cli", "--vault", "v", "task", "set", "--by", "operator", "--",
				"My Task", "flag", "false"},
		}))
	})

	It("passes a refused close's token and sentence through", func() {
		vault.sessionID = "sid-2"
		closer.refusal = "dirty-worktree"
		closer.detail = "the worktree has uncommitted changes"
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal("refused:dirty-worktree"))
		Expect(result.Detail).To(Equal("the worktree has uncommitted changes"))
		Expect(result.Steps[len(result.Steps)-1].OK).To(BeFalse())
	})

	It("answers stopped when no session is recorded", func() {
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
		Expect(result.SessionID).To(BeEmpty())
		Expect(closer.closed).To(BeEmpty())
		Expect(stepNames(result)).NotTo(ContainElement(managerfleet.StopStepClose))
	})

	It("runs goal-standdown for a goal", func() {
		result, err := serve(`{"vault":"v","kind":"goal","name":"G"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
		Expect(scripts.calls).To(Equal([][]string{
			{"python3", "/sup/scripts/manager-liveness.py", "--stop",
				"--subject=G", "--branch=goal"},
			{"python3", "/sup/scripts/goal-standdown.py", "--subject=G", "--vault=v"},
		}))
		Expect(vault.calls[1]).To(ContainElements("goal", "--by", "operator"))
	})

	It("runs the marker only for a topic, and sets its flag without --by", func() {
		vault.sessionID = "sid-3"
		result, err := serve(`{"vault":"v","kind":"topic","name":"Tp"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(scripts.calls).To(Equal([][]string{
			{"python3", "/sup/scripts/manager-liveness.py", "--stop",
				"--subject=Tp", "--branch=topic"},
		}))
		Expect(vault.calls[1]).To(Equal([]string{
			"vault-cli", "--vault", "v", "topic", "set", "--", "Tp", "flag", "false",
		}))
	})

	It("reports a no-task stand-down verdict as a failed step and goes on", func() {
		scripts.results["task-standdown.py"] = pkg.ScriptResult{
			Stdout: "no-task\t", Stderr: "no such task", ExitCode: 1,
		}
		vault.sessionID = "sid-4"
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Steps[1].OK).To(BeTrue())
		Expect(result.Steps[2].OK).To(BeFalse())
		Expect(result.Steps[2].Output).To(ContainSubstring("no-task"))
		Expect(result.Steps[2].Output).To(ContainSubstring("no such task"))
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
	})

	It("reports a cannot-tell verdict that exited 0 as a failed step", func() {
		scripts.results["goal-standdown.py"] = pkg.ScriptResult{Stdout: "cannot-tell\tG"}
		result, err := serve(`{"vault":"v","kind":"goal","name":"G"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Steps[2].OK).To(BeFalse())
	})

	It("reports a failed flag write and still closes", func() {
		vault.setErr = stderrors.New("boom")
		vault.sessionID = "sid-5"
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Steps[3].Step).To(Equal(managerfleet.StopStepClearFlag))
		Expect(result.Steps[3].OK).To(BeFalse())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
	})

	It("refuses an unreadable page and writes nothing", func() {
		vault.getErr = stderrors.New("unreadable")
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedPageUnreadable))
		Expect(result.Detail).To(ContainSubstring("unreadable"))
		Expect(stepNames(result)).To(Equal([]string{managerfleet.StopStepReadSession}))
		Expect(scripts.calls).To(BeEmpty())
		Expect(vault.calls).To(HaveLen(1))
		Expect(vault.calls[0]).To(ContainElement("get"))
		Expect(closer.closed).To(BeEmpty())
	})

	It("carries vault-cli's stderr into a failed step's output", func() {
		vault.getErr = &exec.ExitError{Stderr: []byte("page not found: T")}
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedPageUnreadable))
		Expect(result.Steps[0].Output).To(ContainSubstring("page not found: T"))
		Expect(result.Detail).To(ContainSubstring("page not found: T"))
	})

	It("answers close-worker-unrunnable when the closer errors", func() {
		vault.sessionID = "sid-7"
		closer.err = stderrors.New("exec: python3 not found")
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedCloseUnrunnable))
		Expect(result.Detail).To(ContainSubstring("python3 not found"))
		Expect(result.Steps[len(result.Steps)-1].OK).To(BeFalse())
	})

	It("answers close-worker-unrunnable with no closer configured", func() {
		vault.sessionID = "sid-8"
		stopper.Closer = nil
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedCloseUnrunnable))
		Expect(result.Detail).To(ContainSubstring("not configured"))
	})

	It("reports unconfigured scripts as failed steps and still closes", func() {
		vault.sessionID = "sid-9"
		stopper.ScriptsDir = " "
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(scripts.calls).To(BeEmpty())
		Expect(result.Steps[1].Step).To(Equal(managerfleet.StopStepMarker))
		Expect(result.Steps[1].OK).To(BeFalse())
		Expect(result.Steps[1].Output).To(ContainSubstring("not configured"))
		Expect(result.Steps[2].OK).To(BeFalse())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
	})

	It("errors without a driver and writes nothing", func() {
		stopper.Driver = nil
		_, err := stopper.Serve(ctx, []byte(`{"vault":"v","kind":"task","name":"T"}`))
		Expect(err).To(HaveOccurred())
		Expect(scripts.calls).To(BeEmpty())
		Expect(vault.calls).To(BeEmpty())
	})

	It("queues behind a busy slot and gives up when its request ends", func() {
		vault.sessionID = "sid-10"
		release := make(chan struct{})
		entered := make(chan struct{})
		stopper.Closer = &ctxCloser{hook: func(context.Context) {
			close(entered)
			<-release
		}}
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, err := stopper.Serve(ctx, []byte(`{"vault":"v","kind":"task","name":"T"}`))
			Expect(err).NotTo(HaveOccurred())
		}()
		Eventually(entered).Should(BeClosed())

		otherVault := &stopVaultCLI{sessionID: "sid-11"}
		otherScripts := &stopScripts{results: map[string]pkg.ScriptResult{}}
		queued := &managerfleet.Stopper{
			Driver: stopper.Driver, Scripts: otherScripts, Python: "python3",
			ScriptsDir: "/sup/scripts", VaultCLI: otherVault, Closer: &fakeCloser{},
		}
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, err := queued.Serve(short, []byte(`{"vault":"v","kind":"task","name":"U"}`))
		Expect(err).To(HaveOccurred())
		Expect(otherVault.calls).To(BeEmpty())
		Expect(otherScripts.calls).To(BeEmpty())

		close(release)
		Eventually(done).Should(BeClosed())
	})

	It("runs the close under its own bound, detached from the request", func() {
		vault.sessionID = "sid-12"
		parent, cancelParent := context.WithCancel(ctx)
		defer cancelParent()
		var closeErr error
		var deadline time.Time
		var hasDeadline bool
		stopper.Closer = &ctxCloser{hook: func(closeCtx context.Context) {
			cancelParent()
			closeErr = closeCtx.Err()
			deadline, hasDeadline = closeCtx.Deadline()
		}}
		before := time.Now()
		out, err := stopper.Serve(parent, []byte(`{"vault":"v","kind":"task","name":"T"}`))
		Expect(err).NotTo(HaveOccurred())
		var result managerfleet.StopResult
		Expect(json.Unmarshal(out, &result)).To(Succeed())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(closeErr).NotTo(HaveOccurred())
		Expect(hasDeadline).To(BeTrue())
		Expect(deadline).To(BeTemporally("~", before.Add(managerfleet.StopTimeout), 5*time.Second))
	})

	It("is idempotent: a second call re-runs the markers and retries the close", func() {
		vault.sessionID = "sid-6"
		closer.refusal = "busy"
		first, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Result).To(Equal("refused:busy"))
		closer.refusal = ""
		second, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Result).To(Equal(managerfleet.StopClosed))
		Expect(scripts.calls).To(HaveLen(4))
	})

	DescribeTable("refuses a malformed request before writing anything",
		func(body string) {
			_, err := stopper.Serve(ctx, []byte(body))
			Expect(err).To(HaveOccurred())
			Expect(stderrors.Is(err, pkg.ErrInvalidStopRequest)).To(BeTrue())
			Expect(scripts.calls).To(BeEmpty())
			Expect(vault.calls).To(BeEmpty())
		},
		Entry("not JSON", `nope`),
		Entry("unknown kind", `{"vault":"v","kind":"theme","name":"T"}`),
		Entry("no name", `{"vault":"v","kind":"task","name":" "}`),
		Entry("no vault", `{"vault":"","kind":"task","name":"T"}`),
		Entry("flag-like vault", `{"vault":"-x","kind":"task","name":"T"}`),
		Entry("multi-line name", `{"vault":"v","kind":"task","name":"a\nb"}`),
		Entry("over-long name", `{"vault":"v","kind":"task","name":"`+
			strings.Repeat("n", managerfleet.MaxStopFieldBytes+1)+`"}`),
		Entry("over-long vault", `{"vault":"`+
			strings.Repeat("v", managerfleet.MaxStopFieldBytes+1)+`","kind":"task","name":"T"}`),
	)

	It("accepts a name of exactly the cap", func() {
		name := strings.Repeat("n", managerfleet.MaxStopFieldBytes)
		result, err := serve(`{"vault":"v","kind":"topic","name":"` + name + `"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
	})

	It("keeps a dash-leading name a value", func() {
		result, err := serve(`{"vault":"v","kind":"topic","name":"-weird"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.Join(scripts.calls[0], " ")).To(ContainSubstring("--subject=-weird"))
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
	})
	It("runs the marker step through the in-process liveness port when wired", func() {
		var got []string
		stopper.Liveness = func(_ context.Context, args ...string) (string, string, int, error) {
			got = args
			return "stopped\n", "", 0, nil
		}
		vault.sessionID = "sid-1"
		result, err := serve(`{"vault":"v","kind":"task","name":"My Task"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]string{"--stop", "--subject=My Task", "--branch=task"}))
		for _, call := range scripts.calls {
			Expect(call[1]).NotTo(ContainSubstring("manager-liveness"))
		}
		Expect(result.Steps[1].Step).To(Equal(managerfleet.StopStepMarker))
		Expect(result.Steps[1].OK).To(BeTrue())
	})
})
