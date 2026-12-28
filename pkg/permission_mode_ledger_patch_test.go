// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/bborbe/run"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// retryLedger is a LedgerReader whose Patch fails a configured number of times
// and then succeeds, recording every permission_mode it was asked to write.
type retryLedger struct {
	mu       sync.Mutex
	failures int
	calls    int
	modes    []string
}

func (l *retryLedger) Rows(context.Context) ([]LedgerRow, error) { return nil, nil }

func (l *retryLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *retryLedger) Patch(_ context.Context, _ string, patch LedgerPatch) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.failures > 0 {
		l.failures--
		return errors.New("connection refused")
	}
	if raw, ok := patch["permission_mode"]; ok {
		var mode string
		if err := json.Unmarshal(raw, &mode); err == nil {
			l.modes = append(l.modes, mode)
		}
	}
	return nil
}

func (l *retryLedger) recorded() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.modes...)
}

func (l *retryLedger) patchCalls() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

var _ = ginkgo.Describe("permission mode ledger patch", func() {
	ginkgo.BeforeEach(func() {
		originalSync := permissionModeLedgerPatchBackoff
		originalBackground := permissionModeLedgerBackgroundBackoff
		permissionModeLedgerPatchBackoff = []time.Duration{0, 0, 0}
		permissionModeLedgerBackgroundBackoff = nil
		ginkgo.DeferCleanup(func() {
			permissionModeLedgerPatchBackoff = originalSync
			permissionModeLedgerBackgroundBackoff = originalBackground
		})
	})

	ginkgo.It("retries a failed patch and records the mode when the store recovers", func() {
		ledger := &retryLedger{failures: 2}
		sup := &supervisor{ledger: ledger}
		recorded := sup.patchLedgerPermissionMode(
			context.Background(), "s1", func() string { return "acceptEdits" },
		)
		gomega.Expect(recorded).To(gomega.BeTrue())
		gomega.Expect(ledger.patchCalls()).To(gomega.Equal(3))
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"acceptEdits"}))
	})

	// A late retry of an older switch must never overwrite a newer one: every
	// attempt reads the child's CURRENT mode, not the value captured first.
	ginkgo.It("writes the current mode at each attempt, never the first captured value", func() {
		ledger := &retryLedger{failures: 1}
		sup := &supervisor{ledger: ledger}
		attempts := 0
		recorded := sup.patchLedgerPermissionMode(
			context.Background(), "s1", func() string {
				attempts++
				if attempts == 1 {
					return "acceptEdits"
				}
				return "auto"
			},
		)
		gomega.Expect(recorded).To(gomega.BeTrue())
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"auto"}))
	})

	// The synchronous attempts fail and the reply already answered
	// ledger_recorded: false; the tracked background retry still lands the mode.
	ginkgo.It("retries in the background after the synchronous attempts fail", func() {
		permissionModeLedgerPatchBackoff = []time.Duration{0}
		permissionModeLedgerBackgroundBackoff = []time.Duration{time.Millisecond}
		ledger := &retryLedger{failures: 1}
		ctx, cancel := context.WithCancel(context.Background())
		ginkgo.DeferCleanup(cancel)
		sup := &supervisor{
			ledger:              ledger,
			permissionModeRetry: run.NewBackgroundRunner(ctx),
		}
		recorded := sup.patchLedgerPermissionMode(
			ctx, "s1", func() string { return "acceptEdits" },
		)
		gomega.Expect(recorded).To(gomega.BeFalse())
		gomega.Eventually(ledger.recorded, "2s").Should(gomega.Equal([]string{"acceptEdits"}))
	})

	ginkgo.It("never writes an empty or unknown mode over a valid row value", func() {
		for _, mode := range []string{"", "   ", "superuser", "ACCEPTEDITS"} {
			ledger := &retryLedger{}
			sup := &supervisor{ledger: ledger}
			recorded := sup.patchLedgerPermissionMode(
				context.Background(), "s1", func() string { return mode },
			)
			gomega.Expect(recorded).To(gomega.BeFalse(), "mode %q", mode)
			gomega.Expect(ledger.patchCalls()).To(gomega.Equal(0), "mode %q", mode)
		}
	})

	ginkgo.It("carries the child's reported mode in the terminal turn-end patch", func() {
		ledger := &retryLedger{}
		child := &child{id: "s1", ledger: ledger}
		child.session.PermissionMode = "acceptEdits"
		child.applyVerdict(
			1, true, context.Background(),
			NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
		)
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"acceptEdits"}))
	})

	ginkgo.It("never writes an empty or unknown mode from the terminal patch", func() {
		for _, mode := range []string{"", "superuser"} {
			ledger := &retryLedger{}
			child := &child{id: "s1", ledger: ledger}
			child.session.PermissionMode = mode
			child.applyVerdict(
				1, true, context.Background(),
				NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
			)
			gomega.Expect(ledger.patchCalls()).To(gomega.Equal(1), "mode %q", mode)
			gomega.Expect(ledger.recorded()).To(gomega.BeEmpty(), "mode %q", mode)
		}
	})
})

// recordedModeSupervisor is a supervisor fake that reports the ledger-patch
// outcome, so the reply can be checked without a real store.
type recordedModeSupervisor struct {
	modeSupervisor
	ledgerRecorded bool
}

func (s *recordedModeSupervisor) SetPermissionModeRecorded(
	_ context.Context,
	id, mode string,
) (string, bool, error) {
	s.calls = append(s.calls, modeCall{ID: id, Mode: mode})
	return mode, s.ledgerRecorded, nil
}

var _ = ginkgo.Describe("set_agent_permission_mode ledger_recorded", func() {
	newServer := func(ledgerRecorded bool) (*RosterToolServer, *recordedModeSupervisor) {
		supervisor := &recordedModeSupervisor{
			modeSupervisor: modeSupervisor{sessions: map[string]*Session{
				"worker-1": heldSession("worker-1", "auto"),
			}},
			ledgerRecorded: ledgerRecorded,
		}
		ledger := &rosterLedger{}
		return &RosterToolServer{
			Roster: NewRoster(
				supervisor, ledger, &rosterLiveness{live: map[string]struct{}{}}, nil, nil,
			),
			Supervisor: supervisor,
			Ledger:     ledger,
			Locks:      NewSessionLocks(),
		}, supervisor
	}

	ginkgo.It("reports ledger_recorded true when the patch landed", func() {
		server, _ := newServer(true)
		result := callSetMode(server, "worker-1", "acceptEdits")
		gomega.Expect(result.IsError).To(gomega.BeFalse())
		reply := decodeSetModeReply(result.Text)
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("ledger_recorded", true))
		gomega.Expect(reply).NotTo(gomega.HaveKey("ledger_warning"))
	})

	// A lost switch must say plainly that a resume could use the old mode.
	ginkgo.It("reports ledger_recorded false with a warning when the patch failed", func() {
		server, _ := newServer(false)
		result := callSetMode(server, "worker-1", "acceptEdits")
		gomega.Expect(result.IsError).To(gomega.BeFalse())
		reply := decodeSetModeReply(result.Text)
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("ledger_recorded", false))
		warning, ok := reply["ledger_warning"].(string)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(warning).To(gomega.ContainSubstring("resume"))
		gomega.Expect(warning).To(gomega.ContainSubstring("old mode"))
	})
})
