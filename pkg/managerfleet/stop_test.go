// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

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
		vault   *stopVaultCLI
		closer  *fakeCloser
		stopper *managerfleet.Stopper
	)

	BeforeEach(func() {
		ctx = context.Background()
		vault = &stopVaultCLI{}
		closer = &fakeCloser{}
		stopper = &managerfleet.Stopper{
			Driver:   &managerfleet.Driver{},
			VaultCLI: vault,
			Closer:   closer,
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

	It("clears running, closes the session, and touches no flag", func() {
		vault.sessionID = "sid-1"
		result, err := serve(`{"vault":"v","kind":"task","name":"My Task"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(result.SessionID).To(Equal("sid-1"))
		Expect(closer.closed).To(Equal([]string{"sid-1"}))
		Expect(stepNames(result)).To(Equal([]string{
			managerfleet.StopStepReadSession, managerfleet.StopStepClearRunning,
			managerfleet.StopStepClose,
		}))
		for _, step := range result.Steps {
			Expect(step.OK).To(BeTrue(), step.Step)
		}
		Expect(vault.calls).To(Equal([][]string{
			{"vault-cli", "--vault", "v", "task", "get", "--", "My Task", "claude_session_id"},
			{"vault-cli", "--vault", "v", "task", "set", "--", "My Task", "running", "false"},
		}))
		for _, call := range vault.calls {
			Expect(call).NotTo(ContainElement("flag"))
		}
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

	It("answers stopped when no session is recorded, after clearing running", func() {
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
		Expect(result.SessionID).To(BeEmpty())
		Expect(closer.closed).To(BeEmpty())
		Expect(stepNames(result)).To(Equal([]string{
			managerfleet.StopStepReadSession, managerfleet.StopStepClearRunning,
		}))
		Expect(stepNames(result)).NotTo(ContainElement(managerfleet.StopStepClose))
	})

	It("clears running on a goal with the goal kind", func() {
		result, err := serve(`{"vault":"v","kind":"goal","name":"G"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
		Expect(vault.calls[1]).To(Equal([]string{
			"vault-cli", "--vault", "v", "goal", "set", "--", "G", "running", "false",
		}))
	})

	It("clears running on a topic with the topic kind", func() {
		vault.sessionID = "sid-3"
		result, err := serve(`{"vault":"v","kind":"topic","name":"Tp"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(vault.calls[1]).To(Equal([]string{
			"vault-cli", "--vault", "v", "topic", "set", "--", "Tp", "running", "false",
		}))
	})

	It("reports a failed running write and still closes", func() {
		vault.setErr = stderrors.New("boom")
		vault.sessionID = "sid-5"
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Steps[1].Step).To(Equal(managerfleet.StopStepClearRunning))
		Expect(result.Steps[1].OK).To(BeFalse())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
	})

	It("refuses an unreadable page and writes nothing", func() {
		vault.getErr = stderrors.New("unreadable")
		result, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedPageUnreadable))
		Expect(result.Detail).To(ContainSubstring("unreadable"))
		Expect(stepNames(result)).To(Equal([]string{managerfleet.StopStepReadSession}))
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

	It("errors without a driver and writes nothing", func() {
		stopper.Driver = nil
		_, err := stopper.Serve(ctx, []byte(`{"vault":"v","kind":"task","name":"T"}`))
		Expect(err).To(HaveOccurred())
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
		queued := &managerfleet.Stopper{
			Driver: stopper.Driver, VaultCLI: otherVault, Closer: &fakeCloser{},
		}
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, err := queued.Serve(short, []byte(`{"vault":"v","kind":"task","name":"U"}`))
		Expect(err).To(HaveOccurred())
		Expect(otherVault.calls).To(BeEmpty())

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

	It("is idempotent: a second call re-clears running and retries the close", func() {
		vault.sessionID = "sid-6"
		closer.refusal = "busy"
		first, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Result).To(Equal("refused:busy"))
		closer.refusal = ""
		second, err := serve(`{"vault":"v","kind":"task","name":"T"}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Result).To(Equal(managerfleet.StopClosed))
		Expect(vault.calls).To(HaveLen(4))
	})

	DescribeTable("refuses a malformed request before writing anything",
		func(body string) {
			_, err := stopper.Serve(ctx, []byte(body))
			Expect(err).To(HaveOccurred())
			Expect(stderrors.Is(err, pkg.ErrInvalidStopRequest)).To(BeTrue())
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
		Expect(vault.calls[1]).To(ContainElement("-weird"))
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
	})
})
