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
	l.calls++
	failed := l.failures > 0
	if failed {
		l.failures--
	}
	l.mu.Unlock()
	if failed {
		return errors.New("connection refused")
	}
	l.record(patch)
	return nil
}

func (l *retryLedger) record(patch LedgerPatch) {
	raw, ok := patch["permission_mode"]
	if !ok {
		return
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return
	}
	l.mu.Lock()
	l.modes = append(l.modes, mode)
	l.mu.Unlock()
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

// gatedLedger blocks the FIRST Patch call inside the store until releaseFirst is
// closed, signalling firstEntered on entry. It is how a test holds one patch
// mid-write so a newer switch can race it: the older, wider mode must never be
// the last value written.
type gatedLedger struct {
	mu            sync.Mutex
	calls         int
	modes         []string
	firstEntered  chan struct{}
	secondEntered chan struct{}
	releaseFirst  chan struct{}
}

func (l *gatedLedger) Rows(context.Context) ([]LedgerRow, error) { return nil, nil }

func (l *gatedLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *gatedLedger) Patch(_ context.Context, _ string, patch LedgerPatch) error {
	l.mu.Lock()
	l.calls++
	call := l.calls
	l.mu.Unlock()
	if call == 1 && l.releaseFirst != nil {
		if l.firstEntered != nil {
			close(l.firstEntered)
		}
		<-l.releaseFirst
	}
	if call == 2 && l.secondEntered != nil {
		close(l.secondEntered)
	}
	if raw, ok := patch["permission_mode"]; ok {
		var mode string
		if err := json.Unmarshal(raw, &mode); err == nil {
			l.mu.Lock()
			l.modes = append(l.modes, mode)
			l.mu.Unlock()
		}
	}
	return nil
}

func (l *gatedLedger) recorded() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.modes...)
}

// testChild builds a child holding mode, owned by sup, and registers it as the
// supervisor's current child for id.
func testChild(sup *supervisor, id, mode string) *child {
	c := &child{id: id, ledger: sup.ledger, owner: sup}
	c.session.PermissionMode = mode
	sup.sessions[id] = c
	return c
}

func setChildMode(c *child, mode string) {
	c.mutex.Lock()
	c.session.PermissionMode = mode
	c.mutex.Unlock()
}

var _ = ginkgo.Describe("permission mode ledger patch", func() {
	ginkgo.BeforeEach(func() {
		originalBackground := permissionModeLedgerBackgroundBackoff
		permissionModeLedgerBackgroundBackoff = nil
		ginkgo.DeferCleanup(func() {
			permissionModeLedgerBackgroundBackoff = originalBackground
		})
	})

	// ⚠️ An older, wider mode must not overwrite a newer, narrower one. The
	// older child's terminal verdict is held inside the store while the resumed
	// child (same id, narrower mode) files its own verdict; the last value
	// written must be the resumed child's mode.
	ginkgo.It("never lets an older child's terminal verdict overwrite the resumed child's narrower mode", func() {
		ledger := &gatedLedger{
			firstEntered:  make(chan struct{}),
			secondEntered: make(chan struct{}),
			releaseFirst:  make(chan struct{}),
		}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		older := testChild(sup, "s1", "acceptEdits")
		resumed := &child{id: "s1", ledger: ledger, owner: sup}
		resumed.session.PermissionMode = "default"
		// The resumed child now holds the id — the older child is no longer current.
		sup.sessions["s1"] = resumed

		olderDone := make(chan struct{})
		go func() {
			defer close(olderDone)
			older.applyVerdict(
				1, true, context.Background(),
				NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
			)
		}()
		gomega.Eventually(ledger.firstEntered, "2s").Should(gomega.BeClosed())

		resumedDone := make(chan struct{})
		go func() {
			defer close(resumedDone)
			resumed.applyVerdict(
				2, true, context.Background(),
				NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
			)
		}()
		// Wait briefly for the newer verdict to reach the store: on unserialized
		// code it lands while the older write is still held, and the older write
		// then overwrites it. Serialized, it cannot enter until the older write
		// finishes.
		select {
		case <-ledger.secondEntered:
		case <-time.After(200 * time.Millisecond):
		}
		close(ledger.releaseFirst)
		gomega.Eventually(olderDone, "2s").Should(gomega.BeClosed())
		gomega.Eventually(resumedDone, "2s").Should(gomega.BeClosed())

		recorded := ledger.recorded()
		gomega.Expect(recorded).NotTo(gomega.BeEmpty())
		gomega.Expect(recorded[len(recorded)-1]).To(gomega.Equal("default"))
	})

	// A patch read is serialized against a newer switch's write: the first
	// patch is held inside the store while the child switches to the narrower
	// mode and a second patch runs. The second patch waits for the first to
	// finish, then writes the newer mode last.
	ginkgo.It("serializes a patch read and write against a newer narrower switch", func() {
		ledger := &gatedLedger{
			firstEntered:  make(chan struct{}),
			secondEntered: make(chan struct{}),
			releaseFirst:  make(chan struct{}),
		}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		c := testChild(sup, "s1", "acceptEdits")

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			sup.patchLedgerPermissionMode(context.Background(), "s1", c)
		}()
		gomega.Eventually(ledger.firstEntered, "2s").Should(gomega.BeClosed())

		setChildMode(c, "default")
		secondDone := make(chan struct{})
		go func() {
			defer close(secondDone)
			sup.patchLedgerPermissionMode(context.Background(), "s1", c)
		}()
		select {
		case <-ledger.secondEntered:
		case <-time.After(200 * time.Millisecond):
		}
		close(ledger.releaseFirst)
		gomega.Eventually(firstDone, "2s").Should(gomega.BeClosed())
		gomega.Eventually(secondDone, "2s").Should(gomega.BeClosed())

		recorded := ledger.recorded()
		gomega.Expect(recorded).To(gomega.Equal([]string{"acceptEdits", "default"}))
	})

	// The synchronous attempt is ONE try: a failed first patch returns
	// immediately, reports a real write failure, and leaves the rest to the
	// background retry.
	ginkgo.It("makes one synchronous attempt and reports the real write failure", func() {
		ledger := &retryLedger{failures: 2}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		c := testChild(sup, "s1", "acceptEdits")
		recorded, writeFailed := sup.patchLedgerPermissionMode(
			context.Background(), "s1", c,
		)
		gomega.Expect(recorded).To(gomega.BeFalse())
		gomega.Expect(writeFailed).To(gomega.BeTrue())
		gomega.Expect(ledger.patchCalls()).To(gomega.Equal(1))
	})

	// A lost patch is retried in the background after the reply already said
	// ledger_recorded: false; the retry lands the mode.
	ginkgo.It("retries in the background after the synchronous attempt fails", func() {
		permissionModeLedgerBackgroundBackoff = []time.Duration{time.Millisecond}
		ledger := &retryLedger{failures: 1}
		ctx, cancel := context.WithCancel(context.Background())
		ginkgo.DeferCleanup(cancel)
		sup := &supervisor{
			ledger:              ledger,
			sessions:            map[string]*child{},
			permissionModeRetry: run.NewBackgroundRunner(ctx),
		}
		c := testChild(sup, "s1", "acceptEdits")
		recorded, writeFailed := sup.patchLedgerPermissionMode(ctx, "s1", c)
		gomega.Expect(recorded).To(gomega.BeFalse())
		gomega.Expect(writeFailed).To(gomega.BeTrue())
		gomega.Eventually(ledger.recorded, "2s").Should(gomega.Equal([]string{"acceptEdits"}))
	})

	// Cancelling the process context stops the background retry: nothing more
	// is written after the synchronous attempt failed.
	ginkgo.It("stops the background retry when the context is cancelled", func() {
		permissionModeLedgerBackgroundBackoff = []time.Duration{200 * time.Millisecond}
		ledger := &retryLedger{failures: 1}
		ctx, cancel := context.WithCancel(context.Background())
		ginkgo.DeferCleanup(cancel)
		sup := &supervisor{
			ledger:              ledger,
			sessions:            map[string]*child{},
			permissionModeRetry: run.NewBackgroundRunner(ctx),
		}
		c := testChild(sup, "s1", "acceptEdits")
		recorded, _ := sup.patchLedgerPermissionMode(ctx, "s1", c)
		gomega.Expect(recorded).To(gomega.BeFalse())
		cancel()
		gomega.Consistently(ledger.patchCalls, "400ms", "20ms").Should(gomega.Equal(1))
		gomega.Expect(ledger.recorded()).To(gomega.BeEmpty())
	})

	// A newer switch during the retry delay wins: the retry resolves the child's
	// current mode at write time and never writes the older, wider one.
	ginkgo.It("writes the newer narrower mode when the child switched before the retry fired", func() {
		permissionModeLedgerBackgroundBackoff = []time.Duration{20 * time.Millisecond}
		ledger := &retryLedger{failures: 1}
		ctx, cancel := context.WithCancel(context.Background())
		ginkgo.DeferCleanup(cancel)
		sup := &supervisor{
			ledger:              ledger,
			sessions:            map[string]*child{},
			permissionModeRetry: run.NewBackgroundRunner(ctx),
		}
		c := testChild(sup, "s1", "acceptEdits")
		recorded, _ := sup.patchLedgerPermissionMode(ctx, "s1", c)
		gomega.Expect(recorded).To(gomega.BeFalse())
		setChildMode(c, "default")
		gomega.Eventually(ledger.recorded, "2s").Should(gomega.Equal([]string{"default"}))
	})

	// A resumed child holding the same id wins over the fallback child: the
	// patch writes the resumed child's mode, never the stale child's.
	ginkgo.It("writes the resumed child's mode over the fallback child's mode", func() {
		ledger := &retryLedger{}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		older := testChild(sup, "s1", "acceptEdits")
		testChild(sup, "s1", "default")
		recorded, writeFailed := sup.patchLedgerPermissionMode(
			context.Background(), "s1", older,
		)
		gomega.Expect(recorded).To(gomega.BeTrue())
		gomega.Expect(writeFailed).To(gomega.BeFalse())
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"default"}))
	})

	ginkgo.It("never writes an empty or unknown mode over a valid row value", func() {
		for _, mode := range []string{"", "   ", "superuser", "ACCEPTEDITS"} {
			ledger := &retryLedger{}
			sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
			c := testChild(sup, "s1", mode)
			recorded, writeFailed := sup.patchLedgerPermissionMode(
				context.Background(), "s1", c,
			)
			gomega.Expect(recorded).To(gomega.BeFalse(), "mode %q", mode)
			gomega.Expect(writeFailed).To(gomega.BeFalse(), "mode %q", mode)
			gomega.Expect(ledger.patchCalls()).To(gomega.Equal(0), "mode %q", mode)
		}
	})

	ginkgo.It("reports no write failure when no ledger is wired", func() {
		sup := &supervisor{sessions: map[string]*child{}}
		c := testChild(sup, "s1", "acceptEdits")
		recorded, writeFailed := sup.patchLedgerPermissionMode(
			context.Background(), "s1", c,
		)
		gomega.Expect(recorded).To(gomega.BeFalse())
		gomega.Expect(writeFailed).To(gomega.BeFalse())
	})

	ginkgo.It("carries the child's reported mode in the terminal turn-end patch", func() {
		ledger := &retryLedger{}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		c := testChild(sup, "s1", "acceptEdits")
		c.applyVerdict(
			1, true, context.Background(),
			NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
		)
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"acceptEdits"}))
	})

	ginkgo.It("carries the current child's mode from an older child's terminal patch", func() {
		ledger := &retryLedger{}
		sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
		older := testChild(sup, "s1", "acceptEdits")
		testChild(sup, "s1", "default")
		older.applyVerdict(
			1, true, context.Background(),
			NewTerminalLedgerPatch("done", nil, "2026-12-28T18:00:00Z"),
		)
		gomega.Expect(ledger.recorded()).To(gomega.Equal([]string{"default"}))
	})

	ginkgo.It("never writes an empty or unknown mode from the terminal patch", func() {
		for _, mode := range []string{"", "superuser"} {
			ledger := &retryLedger{}
			sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
			c := testChild(sup, "s1", mode)
			c.applyVerdict(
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
	ledgerRecorded    bool
	ledgerWriteFailed bool
}

func (s *recordedModeSupervisor) SetPermissionModeRecorded(
	_ context.Context,
	id, mode string,
) (string, bool, bool, error) {
	s.calls = append(s.calls, modeCall{ID: id, Mode: mode})
	return mode, s.ledgerRecorded, s.ledgerWriteFailed, nil
}

var _ = ginkgo.Describe("set_agent_permission_mode ledger_recorded", func() {
	newServer := func(
		ledgerRecorded, ledgerWriteFailed bool,
	) (*RosterToolServer, *recordedModeSupervisor) {
		supervisor := &recordedModeSupervisor{
			modeSupervisor: modeSupervisor{sessions: map[string]*Session{
				"worker-1": heldSession("worker-1", "auto"),
			}},
			ledgerRecorded:    ledgerRecorded,
			ledgerWriteFailed: ledgerWriteFailed,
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
		server, _ := newServer(true, false)
		result := callSetMode(server, "worker-1", "acceptEdits")
		gomega.Expect(result.IsError).To(gomega.BeFalse())
		reply := decodeSetModeReply(result.Text)
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("ledger_recorded", true))
		gomega.Expect(reply).NotTo(gomega.HaveKey("ledger_warning"))
	})

	// A lost switch must say plainly that a resume could use the old mode.
	ginkgo.It("reports ledger_recorded false with a warning when the patch failed", func() {
		server, _ := newServer(false, true)
		result := callSetMode(server, "worker-1", "acceptEdits")
		gomega.Expect(result.IsError).To(gomega.BeFalse())
		reply := decodeSetModeReply(result.Text)
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("ledger_recorded", false))
		warning, ok := reply["ledger_warning"].(string)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(warning).To(gomega.ContainSubstring("resume"))
		gomega.Expect(warning).To(gomega.ContainSubstring("old mode"))
	})

	// No ledger wired, or an empty/unknown mode: ledger_recorded is false but
	// NO write failed, so no warning is emitted.
	ginkgo.It("emits no warning when the row was not written without a real write failure", func() {
		server, _ := newServer(false, false)
		result := callSetMode(server, "worker-1", "acceptEdits")
		gomega.Expect(result.IsError).To(gomega.BeFalse())
		reply := decodeSetModeReply(result.Text)
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("ledger_recorded", false))
		gomega.Expect(reply).NotTo(gomega.HaveKey("ledger_warning"))
	})
})
