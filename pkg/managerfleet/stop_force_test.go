// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionterminate"
)

// fakeTerminator answers a fixed sessionterminate.Result and records every call.
type fakeTerminator struct {
	result sessionterminate.Result
	calls  []string
}

func (t *fakeTerminator) Terminate(
	_ context.Context, sessionID, _ string,
) sessionterminate.Result {
	t.calls = append(t.calls, sessionID)
	out := t.result
	if out.SessionID == "" {
		out.SessionID = sessionID
	}
	return out
}

var _ = Describe("Stopper force close", func() {
	var (
		ctx        context.Context
		vault      *stopVaultCLI
		closer     *fakeCloser
		children   *fakeChildren
		terminator *fakeTerminator
		stopper    *managerfleet.Stopper
	)

	intPtr := func(v int) *int { return &v }

	BeforeEach(func() {
		ctx = context.Background()
		vault = &stopVaultCLI{sessionID: "sid-1"}
		closer = &fakeCloser{refusal: "busy-target", detail: "session is busy"}
		children = &fakeChildren{sessions: map[string]*pkg.Session{}}
		terminator = &fakeTerminator{result: sessionterminate.Result{
			Result: sessionterminate.ResultTerminated,
			Detail: "sent SIGTERM to pid 42",
		}}
		stopper = &managerfleet.Stopper{
			Driver:     &managerfleet.Driver{},
			VaultCLI:   vault,
			Closer:     closer,
			Children:   children,
			Terminator: terminator,
		}
	})

	force := func() managerfleet.StopResult {
		out, err := stopper.Serve(ctx, []byte(`{"vault":"v","kind":"task","name":"T","force":true}`))
		Expect(err).NotTo(HaveOccurred())
		var result managerfleet.StopResult
		Expect(json.Unmarshal(out, &result)).To(Succeed())
		return result
	}

	It("kills a busy wrapper child with no busy-target guard", func() {
		vault.sessionID = "sid-busy"
		children.sessions["sid-busy"] = &pkg.Session{
			ID: "sid-busy", State: pkg.StateGenerating, PendingTurns: 2,
		}
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(children.stopped).To(Equal([]string{"sid-busy"}))
		Expect(closer.closed).To(BeEmpty())
		Expect(terminator.calls).To(BeEmpty())
		Expect(vault.calls).To(ContainElement(ContainElement("set")))
	})

	It("kills a gate-held wrapper child with no gate-held guard", func() {
		vault.sessionID = "sid-gate"
		children.sessions["sid-gate"] = &pkg.Session{
			ID: "sid-gate", State: pkg.StateIdle,
			Question: &pkg.Question{RequestID: "req-1", Kind: pkg.AnswerKindPermission},
		}
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(children.stopped).To(Equal([]string{"sid-gate"}))
	})

	It("still refuses a busy wrapper child on the guarded stop", func() {
		vault.sessionID = "sid-busy"
		children.sessions["sid-busy"] = &pkg.Session{
			ID: "sid-busy", State: pkg.StateGenerating, PendingTurns: 2,
		}
		result, err := stopper.Stop(ctx, "v", "task", "T")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopRefusedBusyTarget))
		Expect(children.stopped).To(BeEmpty())
	})

	It("SIGTERMs a non-child session through the registry terminator", func() {
		vault.sessionID = "sid-tab"
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(terminator.calls).To(Equal([]string{"sid-tab"}))
		Expect(closer.closed).To(BeEmpty())
	})

	It("answers closed when the terminator reports already-gone", func() {
		vault.sessionID = "sid-gone"
		terminator.result = sessionterminate.Result{
			Result: sessionterminate.ResultAlreadyGone,
			Detail: "no live process holds this session id",
		}
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
	})

	It("passes a terminator refusal token through", func() {
		vault.sessionID = "sid-unproven"
		terminator.result = sessionterminate.Result{
			Result: sessionterminate.ResultRefusedIdentityUnproven,
			Detail: "the pid cannot be proven to be this session's",
		}
		result := force()
		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedIdentityUnproven))
		Expect(result.Detail).To(ContainSubstring("cannot be proven"))
	})

	It("refuses a force close with no terminator configured", func() {
		vault.sessionID = "sid-tab"
		stopper.Terminator = nil
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopRefusedCloseUnrunnable))
		Expect(result.Detail).To(ContainSubstring("terminator"))
	})

	It("answers closed for an exited child no live pid carries", func() {
		vault.sessionID = "sid-exited"
		children.sessions["sid-exited"] = &pkg.Session{
			ID: "sid-exited", State: pkg.StateExited, ExitCode: intPtr(0),
		}
		stopper.Registry = registryWith("sid-exited", deadPID)
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(result.Detail).To(ContainSubstring("had already ended"))
		Expect(children.stopped).To(BeEmpty())
		Expect(terminator.calls).To(BeEmpty())
	})

	It("falls through to the terminator for an exited child a live pid still carries", func() {
		vault.sessionID = "sid-resumed"
		children.sessions["sid-resumed"] = &pkg.Session{
			ID: "sid-resumed", State: pkg.StateExited, ExitCode: intPtr(0),
		}
		stopper.Registry = registryWith("sid-resumed", os.Getpid())
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(children.stopped).To(BeEmpty())
		Expect(terminator.calls).To(Equal([]string{"sid-resumed"}))
	})

	It("clears running and touches no flag on a force request", func() {
		vault.sessionID = "sid-tab"
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(vault.calls).To(Equal([][]string{
			{"vault-cli", "--vault", "v", "task", "get", "--", "T", "claude_session_id"},
			{"vault-cli", "--vault", "v", "task", "set", "--", "T", "running", "false"},
		}))
	})

	It("answers stopped when no session is recorded, after clearing running", func() {
		vault.sessionID = ""
		result := force()
		Expect(result.Result).To(Equal(managerfleet.StopStopped))
		Expect(terminator.calls).To(BeEmpty())
		Expect(children.stopped).To(BeEmpty())
	})

	It("exposes StopForce directly", func() {
		vault.sessionID = "sid-tab"
		result, err := stopper.StopForce(ctx, "v", "task", "T")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Result).To(Equal(managerfleet.StopClosed))
		Expect(terminator.calls).To(Equal([]string{"sid-tab"}))
	})
})
