// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ledgerVerdictSuite pins the half of the ledger write that the Go port dropped:
// a turn that closes files a terminal verdict, keyed by the child's own session
// id, and a turn that is re-opened says so BEFORE the turn is written.
//
// The child is a real shell process speaking the same JSONL protocol, because
// what is under test is the point in the event stream where the verdict is
// derived — a mock child would pin the mock, not the stream.
//
// verdictTimeout bounds only the STATE polls (`snapshot().State`). Every
// LEDGER-VERDICT assertion goes through awaitVerdict instead, which waits on the
// write itself — see verdictHangGuard for why. Measured 2026-12-09: four CI runs
// failed across three specs in this file (`:123`, `:261`, `:148`), each passing in
// isolation, which is what a wall-clock budget around a real child process costs
// under CI's package parallelism.
const verdictTimeout = "20s"

// verdictHangGuard bounds how long a spec will wait for a verdict write.
//
// ⚠️ **It is a hang guard, not a latency budget, and that distinction IS the fix.**
// The assertion it replaces gave the write 20 s and reported a slow host as a
// failure: the verdict is filed from the child's own goroutine, so under CI's
// package parallelism (18 test binaries competing for a couple of cores) that
// goroutine can be scheduled long after the row was re-opened to `running`, and
// the poll then times out on a machine that is merely busy. Waiting on the write
// itself removes the latency claim entirely; what remains here only distinguishes
// "still running" from "never filed", which is a bug and worth waiting to tell
// apart from a slow box.
const verdictHangGuard = 5 * time.Minute

// verdictStaleSeconds is how long the late-result spec holds its verdict back.
//
// It is chosen against the budget the OLD assertion used, not against a latency
// anyone measured: 22 s is longer than the 20 s that assertion gave the write, so
// on the pre-fix code this spec is red by construction, and on the waiting
// assertion it is green because there is no budget to miss. That is the whole
// point of the number — a delay that the old poll tolerated would prove nothing.
const verdictStaleSeconds = 22

// newFakeLedger builds a fakeLedger wired for awaitVerdict.
//
// A bare `&fakeLedger{}` has no signal channel, so awaitVerdict would have nothing
// to wake on and would sit until the hang guard expired — a spec that fails five
// minutes later for a construction reason. Every spec in this file that waits for
// a verdict builds its ledger here instead.
func newFakeLedger() *fakeLedger {
	return &fakeLedger{signal: make(chan struct{}, 1)}
}

var _ = ginkgo.Describe("terminal ledger verdicts", func() {
	var (
		ctx   context.Context
		dir   string
		store SessionStore
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		store = NewSessionStore(filepath.Join(dir, "sessions"))
	})

	// answeringChild announces itself, then answers every line it reads with the
	// result event the test names. `result` is the child's own terminal event, so
	// what the wrapper writes to the ledger must be this object verbatim.
	//
	// It emits an assistant message before the result on purpose: a result with no
	// assistant message is a zero-turn close, which the daemon now retries — and a
	// retry re-opens the row, so a fixture shaped that way would make every ledger
	// ordering spec here measure the retry instead of the ordering.
	answeringChild := func(result string) string {
		path := filepath.Join(dir, "answering-child.sh")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
			"while IFS= read -r line; do\n" +
			"  printf '%s\\n' '{\"type\":\"assistant\",\"message\":{\"model\":\"m\"}}'\n" +
			"  printf '%s\\n' '" + result + "'\n" +
			"done\n"
		gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())
		return path
	}

	// delayedChild is answeringChild with the result held back by `seconds`, so a
	// spec can prove the assertion WAITS for the verdict instead of budgeting for
	// it. It still emits its assistant message first, for the zero-turn reason
	// above — otherwise the retry would re-open the row and the spec would measure
	// the retry.
	delayedChild := func(result string, seconds int) string {
		path := filepath.Join(dir, "delayed-child.sh")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
			"while IFS= read -r line; do\n" +
			"  printf '%s\\n' '{\"type\":\"assistant\",\"message\":{\"model\":\"m\"}}'\n" +
			"  sleep " + strconv.Itoa(seconds) + "\n" +
			"  printf '%s\\n' '" + result + "'\n" +
			"done\n"
		gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())
		return path
	}

	// silentChild announces itself and then reads its stdin forever without
	// answering, which is what a worker parked inside a long tool call looks like
	// from this side. Killing it leaves the turn open.
	silentChild := func() string {
		path := filepath.Join(dir, "silent-child.sh")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
			"while IFS= read -r line; do\n" +
			"  :\n" +
			"done\n"
		gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())
		return path
	}

	newSupervisor := func(bin string, ledger LedgerReader) *supervisor {
		return &supervisor{
			ctx:       ctx,
			claudeBin: bin,
			now:       libtime.NewCurrentDateTime(),
			selfURL:   "http://localhost:0",
			store:     store,
			sessions:  map[string]*child{},
			pending:   NewPending(),
			ledger:    ledger,
		}
	}

	// patchStatusOf decodes a patch's status field the way the store reads it.
	patchStatusOf := func(patch LedgerPatch) string {
		if patch == nil {
			return ""
		}
		raw, ok := patch["status"]
		if !ok {
			return ""
		}
		var status string
		gomega.Expect(json.Unmarshal(raw, &status)).To(gomega.Succeed())
		return status
	}

	// verdictStatuses returns every status recorded for sessionID, in write order.
	// It is the failure message's evidence: which writes DID land is what separates
	// a missing verdict from a wrong one.
	verdictStatuses := func(ledger *fakeLedger, sessionID string) []string {
		statuses := []string{}
		for _, record := range ledger.patchRecords() {
			if record.sessionID == sessionID {
				statuses = append(statuses, patchStatusOf(record.patch))
			}
		}
		return statuses
	}

	// verdictPatch returns the most recent patch for sessionID whose status is want.
	//
	// Deliberately NOT "the last patch": a deferred re-open or a superseded write
	// can be the final record without saying anything about the verdict, and
	// reading the last record is what made the old assertion order-sensitive to a
	// goroutine the spec does not control.
	verdictPatch := func(ledger *fakeLedger, sessionID, want string) (LedgerPatch, bool) {
		var found LedgerPatch
		var ok bool
		for _, record := range ledger.patchRecords() {
			if record.sessionID == sessionID && patchStatusOf(record.patch) == want {
				found, ok = record.patch, true
			}
		}
		return found, ok
	}

	// awaitVerdict blocks until a patch for sessionID reports want, and returns it.
	//
	// ⚠️ It waits on the ledger's own write signal, never on a poll interval. The
	// write is the event that makes the row terminal, so this assertion holds on a
	// host of any speed: a machine slow enough to delay the verdict goroutine
	// delays this call by exactly as much and then passes. `ledger.signal` must be
	// buffered or the writer could block; the check-before-block loop is what makes
	// a dropped token harmless, since every wake re-reads the recorded patches.
	awaitVerdict := func(ledger *fakeLedger, sessionID, want string) LedgerPatch {
		gomega.Expect(ledger.signal).NotTo(gomega.BeNil(),
			"awaitVerdict needs a signalling ledger — build it with newFakeLedger()")
		// A stopped timer, not time.After: this suite runs thousands of specs, and a
		// five-minute time.After stays on the runtime timer heap until it fires even
		// after the wait it bounds has returned.
		hangGuard := time.NewTimer(verdictHangGuard)
		defer hangGuard.Stop()
		for {
			if patch, ok := verdictPatch(ledger, sessionID, want); ok {
				return patch
			}
			select {
			case <-ledger.signal:
			case <-hangGuard.C:
				gomega.Expect(verdictStatuses(ledger, sessionID)).To(
					gomega.ContainElement(want),
					"no %q verdict was filed for session %s within %s — the writes that landed were %v",
					want, sessionID, verdictHangGuard, verdictStatuses(ledger, sessionID),
				)
				return nil
			}
		}
	}

	ginkgo.It("files a done verdict carrying the child's own result event", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(
			answeringChild(`{"type":"result","subtype":"success","is_error":false}`),
			ledger,
		)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()

		patch := awaitVerdict(ledger, session.ID, "done")
		var result map[string]any
		gomega.Expect(json.Unmarshal(patch["result"], &result)).To(gomega.Succeed())
		gomega.Expect(result["subtype"]).To(gomega.Equal("success"))
		// ended_at is what makes the verdict a point in time rather than a claim;
		// a terminal row without one cannot be ordered against anything.
		gomega.Expect(patch).To(gomega.HaveKey("ended_at"))
		gomega.Expect(string(patch["ended_at"])).NotTo(gomega.Equal(`""`))
	})

	ginkgo.It("files an error verdict when the child's result says it failed", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(
			answeringChild(`{"type":"result","subtype":"error_max_turns","is_error":true}`),
			ledger,
		)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()

		awaitVerdict(ledger, session.ID, "error")
	})

	ginkgo.It("re-opens the row before writing the turn, so a fast result is the later write", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(
			answeringChild(`{"type":"result","subtype":"success","is_error":false}`),
			ledger,
		)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()

		// Wait for the TERMINAL write, not merely for a second record: asserting on
		// `records[len-1]` after "at least two writes" can read the row before the
		// done verdict lands, which is a race in the test, not in the ordering it
		// pins. Measured 2026-12-09 — this spec failed three runs in a row on CI
		// under parallel load while passing in isolation, which is why this now
		// waits on the write rather than on a 20 s budget.
		awaitVerdict(ledger, session.ID, "done")

		// The FIRST write for this session must be the re-open. If the child's
		// result could overtake it, a finished turn would be left reading
		// `running` — the inversion this ordering exists to prevent.
		records := ledger.patchRecords()
		gomega.Expect(records[0].sessionID).To(gomega.Equal(session.ID))
		gomega.Expect(patchStatusOf(records[0].patch)).To(gomega.Equal("running"))
		gomega.Expect(string(records[0].patch["ended_at"])).To(gomega.Equal("null"))
		gomega.Expect(string(records[0].patch["result"])).To(gomega.Equal("null"))
		// The verdict is a LATER write than the re-open, which is the ordering claim
		// this spec exists for. Asserting "the last record is done" instead would
		// also forbid a deferred or superseded write landing afterwards — a
		// different, stronger claim than the one the code makes.
		verdictIndex := -1
		for i, record := range records {
			if patchStatusOf(record.patch) == "done" {
				verdictIndex = i
			}
		}
		gomega.Expect(verdictIndex).To(gomega.BeNumerically(">", 0))
	})

	// The case the 20 s poll could not survive: a result that arrives late.
	//
	// The child holds its result for verdictStaleSeconds — longer than the budget
	// the old assertion gave the write — so on the pre-fix code this spec is red by
	// construction. Waiting on the write itself makes the delay irrelevant: the
	// assertion passes on a host slow enough to delay the verdict goroutine by the
	// same amount, which is exactly the machine CI gives us.
	//
	// It is the falsification for the whole change: without it, "no longer
	// wall-clock bound" is an unproven claim, because every other spec in this file
	// finishes well inside the old budget on a quiet host.
	ginkgo.It("waits for a late result instead of timing out on it", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(
			delayedChild(`{"type":"result","subtype":"success","is_error":false}`, verdictStaleSeconds),
			ledger,
		)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()

		// No budget is named here on purpose — that absence IS the fix. The only
		// bound is the hang guard inside awaitVerdict, which exists to tell a lost
		// verdict apart from a slow one.
		patch := awaitVerdict(ledger, session.ID, "done")
		gomega.Expect(patchStatusOf(patch)).To(gomega.Equal("done"))
	})

	ginkgo.It("files an error verdict for a turn the child left open", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(silentChild(), ledger)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())

		// The turn is open and will never close: the child is killed mid-turn,
		// which is the ported `catch` half of the node's terminal patch.
		gomega.Expect(sup.Stop(ctx, session.ID)).To(gomega.Succeed())

		patch := awaitVerdict(ledger, session.ID, "error")

		var result map[string]any
		gomega.Expect(json.Unmarshal(patch["result"], &result)).To(gomega.Succeed())
		gomega.Expect(result["is_error"]).To(gomega.Equal(true))
		// The store has no `error` column and refuses a patch naming one, so the
		// cause rides inside `result` — an error verdict that names nothing is the
		// silent row this whole change exists to remove.
		gomega.Expect(result["error"]).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("runs the child without a ledger when none is wired", func() {
		sup := newSupervisor(
			answeringChild(`{"type":"result","subtype":"success","is_error":false}`),
			nil,
		)
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()
		gomega.Eventually(func() State {
			sup.mutex.RLock()
			c := sup.sessions[session.ID]
			sup.mutex.RUnlock()
			return c.snapshot().State
		}, verdictTimeout).Should(gomega.Equal(StateIdle))
	})

	// ⚠️ The spawn path and the adopt path each build a `child` by hand, and a
	// field missed at ONE of them is invisible from the other: the open-card keep
	// silently stops working for every freshly spawned worker while the adopt path
	// keeps working. That is exactly what shipped in 14146b4 and was caught in
	// review, so the wiring is pinned here rather than assumed.
	ginkgo.It("wires the attention store onto a spawned child", func() {
		cards := &fakeOpenCards{}
		sup := newSupervisor(answeringChild(`{"type":"result","subtype":"success","is_error":false}`), nil)
		sup.policy.OpenCards = cards
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()
		sup.mutex.RLock()
		spawned := sup.sessions[session.ID]
		sup.mutex.RUnlock()
		gomega.Expect(spawned).NotTo(gomega.BeNil())
		gomega.Expect(spawned.openCards).To(gomega.Equal(cards))
	})

	// ⚠️ The adopt path is the one that can write a FALSE verdict: a successor
	// re-reads the whole event file, so every historical result passes through the
	// same apply() that files one. Without the replay flag, a restart would stamp a
	// fresh ended_at on a turn that ended hours ago — and flip a live mid-turn
	// `running` row to `done`.
	ginkgo.It("files no verdict for a result it merely replays on adoption", func() {
		ledger := newFakeLedger()
		sup := newSupervisor(
			answeringChild(`{"type":"result","subtype":"success","is_error":false}`),
			ledger,
		)
		// ⚠️ INTERACTIVE on purpose. This spec is about the replay path, and it
		// needs a child that OUTLIVES its turn so a successor can adopt it. A
		// headless worker no longer does: `checkTerminalTask` stops it at turn end
		// (`closeHeadlessTurnEnd`), so the successor would find nothing to adopt and
		// the assertion would fail for a reason unrelated to the verdict.
		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir, Mode: SpawnModeInteractive})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()

		awaitVerdict(ledger, session.ID, "done")

		// A successor daemon over the same store adopts the surviving child and
		// replays its event file, which contains that turn's result.
		successorLedger := newFakeLedger()
		successor := newSupervisor(
			answeringChild(`{"type":"result","subtype":"success","is_error":false}`),
			successorLedger,
		)
		report, err := successor.Adopt(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Adopted).To(gomega.ConsistOf(session.ID))
		defer func() { _ = successor.Stop(context.Background(), session.ID) }()

		// Nothing is written: the row already carries that turn's verdict, and a
		// second write would be a new claim about an old turn.
		gomega.Consistently(func() int {
			return len(successorLedger.patchRecords())
		}, "1s").Should(gomega.Equal(0))
	})

	// The verdict is filed off the event loop, so it can still be in flight when
	// the next turn re-opens the row. The store has no compare-and-set, so the
	// guard lives here: a write for a superseded turn is dropped.
	ginkgo.It("drops a verdict whose turn has already been superseded", func() {
		ledger := newFakeLedger()
		c := &child{id: "s1", now: libtime.NewCurrentDateTime(), ledger: ledger, ctx: ctx}
		c.patchVerdict(2, false, ctx, NewTurnStartedLedgerPatch())
		c.patchVerdict(
			1, true, ctx,
			NewTerminalLedgerPatch(
				"done", json.RawMessage(`{"subtype":"success"}`), "2026-11-09T00:00:00Z",
			),
		)
		gomega.Expect(ledger.patchRecords()).To(gomega.HaveLen(1))
		gomega.Expect(patchStatusOf(ledger.patchRecords()[0].patch)).To(gomega.Equal("running"))
	})

	// The mirror of the supersede rule, and the one a `turn < ledgerSeq` guard alone
	// gets wrong: a re-open for a turn that ALREADY has a terminal verdict must not
	// land, or a child that died between the counter increment and the re-open
	// leaves a dead turn reading `running`.
	ginkgo.It("never re-opens a turn that already has a terminal verdict", func() {
		ledger := newFakeLedger()
		c := &child{id: "s1", now: libtime.NewCurrentDateTime(), ledger: ledger, ctx: ctx}
		c.patchVerdict(
			3, true, ctx,
			NewTerminalLedgerPatch(
				"error", json.RawMessage(`{"subtype":"error"}`), "2026-11-09T00:00:00Z",
			),
		)
		c.patchVerdict(3, false, ctx, NewTurnStartedLedgerPatch())
		gomega.Expect(ledger.patchRecords()).To(gomega.HaveLen(1))
		gomega.Expect(patchStatusOf(ledger.patchRecords()[0].patch)).To(gomega.Equal("error"))
	})

	// The send path must never WAIT on a verdict write — but it must not drop the
	// re-open either: a row left at the previous turn's `done` stops the heartbeat
	// poster stamping a live worker. So the write is deferred, and lands once the
	// in-flight one releases the lock.
	ginkgo.It("defers the re-open rather than stalling the turn", func() {
		ledger := newFakeLedger()
		c := &child{id: "s1", now: libtime.NewCurrentDateTime(), ledger: ledger, ctx: ctx}
		c.ledgerMu.Lock()
		c.tryPatchVerdict(1, false, ctx, NewTurnStartedLedgerPatch())
		// The turn's caller was not blocked by the held lock, and nothing was written
		// while it was held.
		gomega.Expect(ledger.patchRecords()).To(gomega.BeEmpty())
		c.ledgerMu.Unlock()
		gomega.Eventually(func() int {
			return len(ledger.patchRecords())
		}, "2s").Should(gomega.Equal(1))
		gomega.Expect(patchStatusOf(ledger.patchRecords()[0].patch)).To(gomega.Equal("running"))
	})

	// A result closes the OLDEST open turn, not the newest one requested. Taking
	// turnSeq here is the defect that let a stale result overwrite a newer turn's
	// re-open.
	ginkgo.It("associates a result with the turn it closes, not the newest one", func() {
		c := &child{}
		c.turnSeq = 2
		c.pendingTurns = 2
		// First result: two were open, so this closes turn 1 and leaves one open.
		c.pendingTurns--
		gomega.Expect(c.closedTurnLocked()).To(gomega.Equal(uint64(1)))
		// Second result closes turn 2.
		c.pendingTurns--
		gomega.Expect(c.closedTurnLocked()).To(gomega.Equal(uint64(2)))
	})

	// A turn that closes DURING a drain must still record its verdict. The daemon
	// cancels its process context on SIGTERM — the cause is `terminated signal
	// received` — before the drain runs, so a verdict written with that context
	// failed to reach the store, and the successor replays the result as history
	// and files nothing either: the turn's outcome was dropped by the restart.
	// Measured 2026-11-23 in the wrapper's stderr log (Library/Logs/claude-wrapper/stderr.log):
	// a drain at 14:47:20 followed by `ledger verdict for session 5df08d81 … failed: …
	// terminated signal received`.
	ginkgo.It("files a turn's verdict even after the process context is cancelled", func() {
		release := filepath.Join(dir, "release-turn")
		// The child announces the turn, then blocks until the spec releases it, so
		// the cancellation lands while the turn is still open — the drain's window.
		path := filepath.Join(dir, "drain-child.sh")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
			"while IFS= read -r line; do\n" +
			"  printf '%s\\n' '{\"type\":\"stream_event\",\"event\":{\"type\":\"message_start\"}}'\n" +
			"  while [ ! -f '" + release + "' ]; do sleep 0.05; done\n" +
			"  printf '%s\\n' '{\"type\":\"assistant\",\"message\":{\"model\":\"m\"}}'\n" +
			"  printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false}'\n" +
			"done\n"
		gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())

		ledger := &ctxHonouringLedger{fake: newFakeLedger()}
		sup := newSupervisor(path, ledger)
		// The child inherits the supervisor's ctx; cancel it to stand in for the
		// SIGTERM that starts a drain.
		processCtx, cancel := context.WithCancel(context.Background())
		sup.ctx = processCtx
		defer cancel()

		session, err := sup.Spawn(ctx, SpawnOptions{Cwd: dir, Mode: SpawnModeInteractive})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer func() { _ = sup.Stop(context.Background(), session.ID) }()
		gomega.Expect(sup.Send(ctx, session.ID, "do the thing")).To(gomega.Succeed())

		// The turn is open and the child is blocked: this is the drain's window.
		gomega.Eventually(func() State {
			sup.mutex.RLock()
			c := sup.sessions[session.ID]
			sup.mutex.RUnlock()
			return c.snapshot().State
		}, verdictTimeout).Should(gomega.Equal(StateGenerating))

		cancel() // the SIGTERM that cancels the process context before the drain
		gomega.Expect(os.WriteFile(release, nil, 0o600)).To(gomega.Succeed())

		awaitVerdict(ledger.fake, session.ID, "done")
	})
})

// ctxHonouringLedger mirrors the real HTTP-backed ledger: it refuses a write
// whose context is already cancelled. The plain fakeLedger records regardless,
// so it cannot observe the shutdown defect the cancelled-context spec exists for.
type ctxHonouringLedger struct {
	fake *fakeLedger
}

func (l *ctxHonouringLedger) Rows(ctx context.Context) ([]LedgerRow, error) {
	return l.fake.Rows(ctx)
}

func (l *ctxHonouringLedger) Post(ctx context.Context, spawnerSessionID string, row LedgerRow) error {
	return l.fake.Post(ctx, spawnerSessionID, row)
}

func (l *ctxHonouringLedger) Patch(ctx context.Context, sessionID string, patch LedgerPatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.fake.Patch(ctx, sessionID, patch)
}
