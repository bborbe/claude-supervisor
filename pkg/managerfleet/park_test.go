// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// fakeDeferrer records every write to the subject's defer_date.
type fakeDeferrer struct {
	deferErr   error
	restoreErr error
	readErr    error
	// deferWritesAnyway makes a failing Defer write the date first, as a vault-cli
	// killed by its deadline after the write does.
	deferWritesAnyway bool
	// refusePast makes Restore refuse a date that is not in the future, as
	// `vault-cli … defer` does ("cannot defer to past date").
	refusePast bool
	// page is the subject's defer_date as the fake vault holds it.
	page     string
	deferred []time.Time
	restored []string
	reads    int
	// restoreCtxErrs is the state of the context each restore was handed.
	restoreCtxErrs []error
}

func (d *fakeDeferrer) Defer(_ context.Context, _ managerfleet.Row, wake time.Time) error {
	if d.deferErr != nil {
		if d.deferWritesAnyway {
			d.page = wake.Format(time.RFC3339)
		}
		return d.deferErr
	}
	d.deferred = append(d.deferred, wake)
	d.page = wake.Format(time.RFC3339)
	return nil
}

func (d *fakeDeferrer) Restore(ctx context.Context, _ managerfleet.Row, previous string) error {
	d.restored = append(d.restored, previous)
	d.restoreCtxErrs = append(d.restoreCtxErrs, ctx.Err())
	if d.restoreErr != nil {
		return d.restoreErr
	}
	if d.refusePast && previous != "" {
		day, err := time.ParseInLocation("2006-01-02", previous, time.Local)
		if err == nil && !day.After(censusNow) {
			return stderrors.New("cannot defer to past date")
		}
	}
	d.page = previous
	return nil
}

func (d *fakeDeferrer) Read(context.Context, managerfleet.Row) (string, error) {
	d.reads++
	return d.page, d.readErr
}

// fakeCloser is close-worker.py: it closes, refuses with a token, or cannot run.
type fakeCloser struct {
	refusal string
	detail  string
	err     error
	closed  []string
}

func (c *fakeCloser) Close(_ context.Context, sessionID string) (string, string, error) {
	if c.err != nil {
		return "", "", c.err
	}
	if c.refusal != "" {
		return c.refusal, c.detail, nil
	}
	c.closed = append(c.closed, sessionID)
	return "", "", nil
}

// fakeCards records every card posted.
type fakeCards struct {
	err   error
	cards []managerfleet.ParkCard
}

func (c *fakeCards) Post(_ context.Context, card managerfleet.ParkCard) error {
	if c.err != nil {
		return c.err
	}
	c.cards = append(c.cards, card)
	return nil
}

// parkRig is a real Parker over the fixture machine, with the terminal, the
// vault write, the close and the board faked.
type parkRig struct {
	f      *fleet
	pane   *fakePane
	defers *fakeDeferrer
	closer *fakeCloser
	cards  *fakeCards
	parker *managerfleet.Parker
}

func newParkRig(f *fleet) *parkRig {
	rig := &parkRig{
		f:      f,
		pane:   &fakePane{pane: "42", screen: idleScreen},
		defers: &fakeDeferrer{},
		closer: &fakeCloser{},
		cards:  &fakeCards{},
	}
	rig.parker = &managerfleet.Parker{
		Driver: f.driver(rig.pane),
		Defer:  rig.defers,
		Closer: rig.closer,
		Cards:  rig.cards,
	}
	return rig
}

// drive drives the manager in its current state, so the park finds it driven.
func (r *parkRig) drive(sessionID string) {
	result, err := r.parker.Driver.Drive(context.Background(), sessionID)
	Expect(err).To(BeNil())
	Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
}

func (r *parkRig) park(sessionID string, wake *time.Time) managerfleet.ParkResult {
	result, err := r.parker.Park(context.Background(), sessionID, wake)
	Expect(err).To(BeNil())
	return result
}

// untouched asserts the park wrote nothing and closed nothing.
func (r *parkRig) untouched() {
	Expect(r.defers.deferred).To(BeEmpty())
	Expect(r.defers.restored).To(BeEmpty())
	Expect(r.closer.closed).To(BeEmpty())
	Expect(r.cards.cards).To(BeEmpty())
}

// undatedGoal files a goal whose one open task names no date: a WAIT-EXTERNAL
// row with nothing to say when the wait ends.
func (f *fleet) undatedGoal(sessionID, goal string) {
	f.goal(goal, "in_progress")
	f.task(goal+" Task", goal, "status: backlog\nphase: todo\n")
	f.manager(sessionID, "goal", goal, testVault)
}

func (f *fleet) parkLedger(kind, subject string) string {
	path, err := managerfleet.ParkLedgerPath(context.Background(), f.state, kind, subject)
	Expect(err).To(BeNil())
	return path
}

// farDate is the wake of the waiting goal: its one task is deferred to 2099, far
// past the cap, so a park defers it for the longest a park may.
var farDate = censusNow.Add(managerfleet.MaxParkWait)

// farDetail is the detail of a park cut to the cap.
const farDetail = "the earliest date its waits name is more than 168h0m0s away; deferred for 168h0m0s"

var _ = Describe("Parker", func() {
	ctx := context.Background()

	It("parks a driven waiting manager: defer first, then close, then record", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(result.Wake).To(Equal(farDate.Format(time.RFC3339)))
		Expect(result.ParkCount).To(Equal(1))
		Expect(result.CardRequested).To(BeFalse())
		Expect(result.Detail).To(Equal(farDetail))
		// The fixture's subject carries no operator flag: parked all the same, and
		// the result says nothing will reopen it.
		Expect(result.ReopenPath).To(Equal(managerfleet.ReopenPathNone))
		Expect(rig.defers.deferred).To(HaveLen(1))
		Expect(rig.defers.deferred[0].Equal(farDate)).To(BeTrue())
		Expect(rig.closer.closed).To(Equal([]string{"s-wait"}))
		Expect(rig.defers.restored).To(BeEmpty())
		// The park types nothing: only the drive's line is on the pane.
		Expect(rig.pane.sent).To(Equal([]string{"/unblock"}))

		record, found, err := managerfleet.ReadParkRecord(ctx, f.parkLedger("goal", "Waiting Goal"))
		Expect(err).To(BeNil())
		Expect(found).To(BeTrue())
		Expect(record).To(Equal(managerfleet.ParkRecord{
			StateKey:  result.StateKey,
			Count:     1,
			ParkedAt:  censusNow.Format(time.RFC3339),
			Wake:      farDate.Format(time.RFC3339),
			SessionID: "s-wait",
		}))

		// The census reports the count and the wake a park would use.
		report, err := f.census().Run(ctx)
		Expect(err).To(BeNil())
		Expect(rowFor(report, "s-wait").ParkCount).To(Equal(1))
		Expect(rowFor(report, "s-wait").Wake).To(Equal(farDate.Format(time.RFC3339)))
	})

	It("names the flagged tick as the reopen path of a flagged subject", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		write(filepath.Join(f.vault, "24 Goals", "Waiting Goal.md"),
			"---\nstatus: in_progress\nflag: true\nflag_set_by: operator\n---\n")
		rig := newParkRig(f)
		rig.drive("s-wait")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.ReopenPath).To(Equal(managerfleet.ReopenPathFlagged))
	})

	It("parks for four hours when a wait names no date", func() {
		f := newFleet()
		f.undatedGoal("s-wait", "Undated Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.Wake).To(Equal(censusNow.Add(4 * time.Hour).Format(time.RFC3339)))
		Expect(result.Detail).To(Equal("its waits name no date; deferred for 4h0m0s"))
		Expect(rig.defers.deferred[0].Equal(censusNow.Add(4 * time.Hour))).To(BeTrue())
	})

	It("does not park a WORKING manager", func() {
		f := newFleet()
		f.goal("Busy Goal", "in_progress")
		f.task("Ready Task", "Busy Goal", "status: next\nphase: planning\n")
		f.manager("s-busy", "goal", "Busy Goal", testVault)
		rig := newParkRig(f)

		result := rig.park("s-busy", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkSkipNotWaitBucket))
		rig.untouched()
	})

	// A live worker makes the manager WORKING, so the bucket check already ends
	// the park; the worker check behind it is what a PARKED worker reaches.
	It("does not park a manager with a live worker", func() {
		f := newFleet()
		f.goal("Busy Goal", "in_progress")
		f.task("Held Task", "Busy Goal",
			"status: hold\nphase: execution\nclaude_session_id: s-worker\n")
		f.session("s-worker", "a worker", os.Getpid())
		f.manager("s-busy", "goal", "Busy Goal", testVault)
		rig := newParkRig(f)

		result := rig.park("s-busy", nil)

		Expect(result.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(result.Result).To(Equal(managerfleet.ParkSkipNotWaitBucket))
		rig.untouched()
	})

	// A parked worker changes no bucket, and it is still a session: a manager is
	// closed only when all its workers are.
	It("does not park a manager with a parked worker", func() {
		f := newFleet()
		f.goal("Parked Goal", "in_progress")
		f.task("Held Task", "Parked Goal",
			"status: hold\nphase: execution\nclaude_session_id: s-worker\n")
		write(filepath.Join(f.sessions, "s-worker.json"),
			fmt.Sprintf(`{"sessionId":"s-worker","pid":%d,"name":"a worker","status":"waiting"}`,
				os.Getpid()))
		f.manager("s-parked", "goal", "Parked Goal", testVault)
		rig := newParkRig(f)
		rig.drive("s-parked")

		result := rig.park("s-parked", nil)

		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(result.Result).To(Equal(managerfleet.ParkSkipLiveWorkers))
		Expect(result.Detail).To(Equal("0 live and 1 parked worker(s) are still open"))
		rig.untouched()
	})

	It("does not park a manager that was not driven in its current state", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)

		Expect(rig.park("s-wait", nil).Result).To(Equal(managerfleet.ParkSkipNotDriven))
		rig.untouched()

		// Driven, then the state moves: it is undriven again.
		rig.drive("s-wait")
		f.task("Another Task", "Waiting Goal", "status: backlog\nphase: todo\n")
		Expect(rig.park("s-wait", nil).Result).To(Equal(managerfleet.ParkSkipNotDriven))
		rig.untouched()
	})

	// A stand-down over runnable work is released by the operator, never parked —
	// although the drive admits it and so it IS driven.
	It("does not park the stood-down row", func() {
		f := newFleet()
		f.goal("Stopped Goal", "in_progress")
		f.task("Stopped Task", "Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-stopped", "goal", "Stopped Goal", testVault)
		write(filepath.Join(f.state, "goal--stopped-goal.stopped"), "")
		rig := newParkRig(f)
		rig.drive("s-stopped")

		result := rig.park("s-stopped", nil)

		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(result.Result).To(Equal(managerfleet.ParkSkipDeliberateStop))
		rig.untouched()
	})

	DescribeTable("requires the wake to be at least an hour away",
		func(ahead time.Duration, expected string) {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			wake := censusNow.Add(ahead)

			result := rig.park("s-wait", &wake)

			Expect(result.Result).To(Equal(expected))
			Expect(result.Wake).To(Equal(wake.Format(time.RFC3339)))
			if expected != managerfleet.ParkParked {
				rig.untouched()
				return
			}
			// The request's wake wins over the date the waits name.
			Expect(rig.defers.deferred[0].Equal(wake)).To(BeTrue())
			Expect(result.Detail).To(Equal("deferred to the wake the request named"))
		},
		Entry("59 minutes out is too short", 59*time.Minute, managerfleet.ParkSkipShortWait),
		Entry("a wake in the past is too short", -time.Hour, managerfleet.ParkSkipShortWait),
		Entry("exactly 60 minutes out parks", 60*time.Minute, managerfleet.ParkParked),
		Entry("a day out parks", 24*time.Hour, managerfleet.ParkParked),
	)

	DescribeTable("leaves a manager whose pane is not idle, with the guard's verdict",
		func(arrange func(rig *parkRig), verdict string) {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			arrange(rig)

			result := rig.park("s-wait", nil)

			Expect(result.Result).To(Equal(verdict))
			rig.untouched()
		},
		// A question to the operator is open on the screen: this manager is not idle
		// in any sense that would let it be closed.
		Entry("an operator ask on screen",
			func(rig *parkRig) { rig.pane.screen = askingScreen }, pkg.VerdictSkipOperatorAsk),
		Entry("a pane mid-turn",
			func(rig *parkRig) { rig.pane.screen = busyScreen }, pkg.VerdictSkipSpinner),
		// Already date-gated: the park changes nothing.
		Entry("a sleeping subject",
			func(rig *parkRig) {
				write(filepath.Join(rig.f.state, "goal--waiting-goal.sleeping"),
					censusNow.Add(time.Hour).Format(time.RFC3339))
			}, pkg.VerdictSkipSleeping),
		Entry("no pane",
			func(rig *parkRig) { rig.pane.pane = "" }, managerfleet.ParkSkipNoPane),
	)

	Describe("when the close is refused", func() {
		It("restores a subject that had no defer_date by clearing it", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			rig.closer.refusal = "task-not-terminal"
			rig.closer.detail = "❌ task-not-terminal: the goal page is in_progress"

			result := rig.park("s-wait", nil)

			Expect(result.Result).To(Equal("refused:task-not-terminal"))
			Expect(result.Detail).To(Equal("❌ task-not-terminal: the goal page is in_progress"))
			Expect(result.ReopenPath).To(BeEmpty())
			Expect(rig.defers.deferred).To(HaveLen(1))
			// The empty previous value is the instruction to clear.
			Expect(rig.defers.restored).To(Equal([]string{""}))
			_, statErr := os.Stat(f.parkLedger("goal", "Waiting Goal"))
			Expect(os.IsNotExist(statErr)).To(BeTrue())
			Expect(result.ParkCount).To(Equal(0))
		})

		// A subject parked before carries a defer_date that has since passed, and
		// vault-cli refuses to defer to a past date. Re-writing it would end every
		// refused re-park in `restore-failed`; an expired date is restored by clearing.
		It("restores an expired previous defer_date by clearing it", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			write(filepath.Join(f.vault, "24 Goals", "Waiting Goal.md"),
				"---\nstatus: in_progress\ndefer_date: \"2026-11-01\"\n---\n")
			rig := newParkRig(f)
			rig.defers.refusePast = true
			rig.drive("s-wait")
			rig.closer.refusal = "busy-target"

			result := rig.park("s-wait", nil)

			Expect(result.Result).To(Equal("refused:busy-target"))
			Expect(rig.defers.restored).To(Equal([]string{""}))
			Expect(rig.defers.page).To(BeEmpty())
		})

		// The worst outcome: deferred, and still open. It must not read like an
		// ordinary refusal.
		It("is loud when the restore fails too", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			rig.closer.refusal = "gate-held"
			rig.closer.detail = "an unanswered gate"
			rig.defers.restoreErr = stderrors.New("vault-cli exited 1")

			result := rig.park("s-wait", nil)

			Expect(result.Result).To(Equal("refused:gate-held; restore-failed"))
			Expect(result.Detail).To(HavePrefix("RESTORE FAILED"))
			Expect(result.Detail).To(ContainSubstring(`goal "Waiting Goal" is still deferred`))
			Expect(result.Detail).To(ContainSubstring("vault-cli exited 1"))
			Expect(result.Detail).To(ContainSubstring("an unanswered gate"))
		})

		It("restores when close-worker.py could not run at all", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			rig.closer.err = stderrors.New("signal: killed")

			result := rig.park("s-wait", nil)

			Expect(result.Result).To(Equal(managerfleet.ParkRefusedCloseUnrunnable))
			Expect(result.Detail).To(ContainSubstring("signal: killed"))
			Expect(rig.defers.restored).To(Equal([]string{""}))
		})
	})

	It("closes nothing when the defer cannot be written", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.defers.deferErr = stderrors.New("vault-cli exited 1")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkRefusedDeferFailed))
		Expect(rig.closer.closed).To(BeEmpty())
		Expect(rig.defers.restored).To(BeEmpty())
	})

	Describe("the consecutive-park count", func() {
		It("posts one operator card on the third park of an unchanged state", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")

			first := rig.park("s-wait", nil)
			second := rig.park("s-wait", nil)
			third := rig.park("s-wait", nil)
			fourth := rig.park("s-wait", nil)

			Expect([]int{first.ParkCount, second.ParkCount, third.ParkCount, fourth.ParkCount}).
				To(Equal([]int{1, 2, 3, 4}))
			Expect([]bool{
				first.CardRequested, second.CardRequested, third.CardRequested, fourth.CardRequested,
			}).To(Equal([]bool{false, false, true, false}))
			Expect(rig.cards.cards).To(HaveLen(1))
			card := rig.cards.cards[0]
			Expect(card.SessionID).To(Equal("s-wait"))
			Expect(card.DedupKey).To(Equal("manager-park-goal--waiting-goal-" + third.StateKey[:12]))
			Expect(card.Payload).To(ContainSubstring(`The goal manager for "Waiting Goal" was parked 3 times`))
			Expect(card.Payload).To(ContainSubstring("- Waiting Goal Task: progressing, deferred to 2099-01-01"))
		})

		It("restarts when the state has moved", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			Expect(rig.park("s-wait", nil).ParkCount).To(Equal(1))
			Expect(rig.park("s-wait", nil).ParkCount).To(Equal(2))

			f.task("Another Task", "Waiting Goal",
				"status: in_progress\nphase: execution\ndefer_date: \"2099-06-01\"\n")
			rig.drive("s-wait")
			moved := rig.park("s-wait", nil)

			Expect(moved.Result).To(Equal(managerfleet.ParkParked))
			Expect(moved.ParkCount).To(Equal(1))
			Expect(moved.CardRequested).To(BeFalse())
			Expect(rig.cards.cards).To(BeEmpty())
		})

		It("still parks, and says so, when the card cannot be posted", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			rig.cards.err = stderrors.New("REFUSED: store is down")
			rig.park("s-wait", nil)
			rig.park("s-wait", nil)

			third := rig.park("s-wait", nil)

			Expect(third.Result).To(Equal(managerfleet.ParkParked))
			Expect(third.CardRequested).To(BeFalse())
			Expect(third.Detail).To(ContainSubstring("the repeated-park card was not posted"))
		})
	})

	It("refuses a manager of another vault family", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.parker.Driver.OwnVault = pkg.DaemonVault{Name: "other-personal"}

		Expect(rig.park("s-wait", nil).Result).To(Equal(managerfleet.ParkRefusedOtherFamily))
		rig.untouched()
	})

	It("refuses a session with no row and an UNRESOLVED manager", func() {
		f := newFleet()
		f.manager("s-ghost", "goal", "Ghost Goal", testVault)
		rig := newParkRig(f)

		Expect(rig.park("nobody", nil).Result).To(Equal(managerfleet.ParkRefusedUnknownSession))
		Expect(rig.park("s-ghost", nil).Result).To(Equal(managerfleet.ParkRefusedUnresolved))
		rig.untouched()
	})

	Describe("Serve", func() {
		It("answers the documented JSON shape", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			rig := newParkRig(f)
			rig.drive("s-wait")
			wake := censusNow.Add(2 * time.Hour).Format(time.RFC3339)

			body, err := rig.parker.Serve(ctx, []byte(`{"session_id":"s-wait","wake":"`+wake+`"}`))

			Expect(err).To(BeNil())
			key := managerfleet.StateKey(managerfleet.BucketWaitExternal, []managerfleet.TaskFacts{{
				Name: "Waiting Goal Task", Status: "in_progress", Phase: "execution",
				DeferDate: "2099-01-01",
			}})
			Expect(body).To(MatchJSON(`{
				"session_id": "s-wait",
				"subject": "Waiting Goal",
				"kind": "goal",
				"bucket": "WAIT-EXTERNAL",
				"state_key": "` + key + `",
				"result": "parked",
				"detail": "deferred to the wake the request named",
				"wake": "` + wake + `",
				"park_count": 1,
				"card_requested": false,
				"reopen_path": "none (unflagged)"
			}`))
		})

		DescribeTable("refuses a malformed request before anything is written",
			func(body string) {
				f := newFleet()
				f.waitingGoal("s-wait", "Waiting Goal")
				rig := newParkRig(f)
				rig.drive("s-wait")

				_, err := rig.parker.Serve(ctx, []byte(body))

				Expect(stderrors.Is(err, pkg.ErrInvalidManagerRequest)).To(BeTrue())
				rig.untouched()
			},
			Entry("not JSON", `nope`),
			Entry("no session id", `{"wake":"2099-01-01T00:00:00Z"}`),
			Entry("a wake that is a bare date", `{"session_id":"s-wait","wake":"2099-01-01"}`),
			Entry("a wake that is not a date", `{"session_id":"s-wait","wake":"tomorrow"}`),
		)
	})
})

var _ = Describe("DefaultWake", func() {
	dated := func(name, date string) managerfleet.TaskFacts {
		return managerfleet.TaskFacts{Name: name, DeferDate: date}
	}
	undated := censusNow.Add(managerfleet.UndatedParkWait)

	DescribeTable("dates the wake from the waits, or falls back to four hours",
		func(open []managerfleet.TaskFacts, wake time.Time, isDated bool) {
			got, gotDated := managerfleet.DefaultWake(censusNow, open)

			Expect(got.Equal(wake)).To(BeTrue(), "got %s", got)
			Expect(gotDated).To(Equal(isDated))
		},
		Entry("the earliest date when every wait is dated",
			[]managerfleet.TaskFacts{dated("B", "2099-03-01"), dated("A", "2099-01-15")},
			time.Date(2099, 1, 15, 0, 0, 0, 0, time.Local), true),
		// Exactly as written: the instant, with its own clock and offset, and no margin.
		Entry("an RFC3339 date exactly as written",
			[]managerfleet.TaskFacts{dated("A", "2099-01-15T16:30:00+02:00"), dated("B", "2099-02-01")},
			time.Date(2099, 1, 15, 14, 30, 0, 0, time.UTC), true),
		Entry("a quoted date",
			[]managerfleet.TaskFacts{dated("A", `"2099-01-15"`)},
			time.Date(2099, 1, 15, 0, 0, 0, 0, time.Local), true),
		Entry("four hours when one wait is undated",
			[]managerfleet.TaskFacts{dated("A", "2099-01-15"), dated("B", "")}, undated, false),
		Entry("four hours when a date has already passed",
			[]managerfleet.TaskFacts{dated("A", "2099-01-15"), dated("B", "2020-01-01")}, undated, false),
		Entry("four hours when a date cannot be read",
			[]managerfleet.TaskFacts{dated("A", "next week")}, undated, false),
		Entry("four hours when there is no open task", nil, undated, false),
	)
})

var _ = Describe("NextParkRecord", func() {
	It("counts on while the state holds and restarts when it moves", func() {
		first := managerfleet.NextParkRecord(managerfleet.ParkRecord{}, false, "k1")
		second := managerfleet.NextParkRecord(first, true, "k1")
		moved := managerfleet.NextParkRecord(second, true, "k2")

		Expect(first.Count).To(Equal(1))
		Expect(second.Count).To(Equal(2))
		Expect(moved.Count).To(Equal(1))
		Expect(moved.StateKey).To(Equal("k2"))
	})
})

// scriptRun is one recorded script invocation.
type scriptRun struct {
	name string
	args []string
}

// fakeScripts is a ScriptRunner with a canned result.
type fakeScripts struct {
	result pkg.ScriptResult
	err    error
	runs   []scriptRun
}

func (s *fakeScripts) RunScript(_ context.Context, name string, args ...string) (pkg.ScriptResult, error) {
	s.runs = append(s.runs, scriptRun{name: name, args: args})
	return s.result, s.err
}

func (s *fakeScripts) RunScriptWithStdin(
	ctx context.Context, _ string, name string, args ...string,
) (pkg.ScriptResult, error) {
	return s.RunScript(ctx, name, args...)
}

// fakeCommands is a CommandRunner that records every argv.
type fakeCommands struct {
	err  error
	out  []byte
	runs [][]string
}

func (c *fakeCommands) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c.runs = append(c.runs, append([]string{name}, args...))
	return c.out, c.err
}

var _ = Describe("the park's script and vault-cli adapters", func() {
	ctx := context.Background()
	row := managerfleet.Row{
		SessionID: "s-wait", Kind: "goal", Subject: "Waiting Goal", Vault: "test-vault",
	}

	DescribeTable("reads close-worker.py's exit and first output line",
		func(result pkg.ScriptResult, refusal, detail string) {
			scripts := &fakeScripts{result: result}
			closer := managerfleet.NewScriptCloser(scripts, "python3", "/scripts/close-worker.py")

			gotRefusal, gotDetail, err := closer.Close(ctx, "s-wait")

			Expect(err).To(BeNil())
			Expect(gotRefusal).To(Equal(refusal))
			Expect(gotDetail).To(Equal(detail))
			// The session id is the script's one argument.
			Expect(scripts.runs).To(Equal([]scriptRun{
				{name: "python3", args: []string{"/scripts/close-worker.py", "s-wait"}},
			}))
		},
		Entry("exit 0 is a close",
			pkg.ScriptResult{Stdout: "🧹 close-worker · session s-wait\n   ✅ closed\n"},
			"", "🧹 close-worker · session s-wait\n   ✅ closed"),
		// `unanchored-closed` is a close outcome printed before the header, not a refusal.
		Entry("exit 0 with the unanchored token is still a close",
			pkg.ScriptResult{Stdout: "unanchored-closed\n🧹 close-worker\n"},
			"", "unanchored-closed\n🧹 close-worker"),
		Entry("exit 1 with a reason token is that refusal, verbatim",
			pkg.ScriptResult{
				ExitCode: 1,
				Stdout:   "task-not-terminal\n❌ task-not-terminal: the goal page is in_progress\n",
			},
			"task-not-terminal", "❌ task-not-terminal: the goal page is in_progress"),
		// The exit code is the authority: a close token over a non-zero exit is a
		// refusal, reported verbatim, with the contradiction spelled out.
		Entry("exit 1 after printing the close outcome is NOT a close",
			pkg.ScriptResult{ExitCode: 1, Stdout: "unanchored-closed\n❌ error: pid 7 still alive\n"},
			"unanchored-closed",
			`close-worker.py printed the close outcome "unanchored-closed" and then exited 1; `+
				"the exit code decides, so the session is treated as NOT closed: ❌ error: pid 7 still alive"),
		Entry("exit 1 with only a token",
			pkg.ScriptResult{ExitCode: 1, Stdout: "busy-target\n"}, "busy-target", "busy-target"),
		// An operational error is printed as a sentence, with no token to pass on.
		Entry("exit 1 with a sentence is a named error",
			pkg.ScriptResult{ExitCode: 1, Stdout: "❌ error: cannot signal pid 7: denied\n"},
			managerfleet.CloseErrorToken, "❌ error: cannot signal pid 7: denied"),
		Entry("exit 2 with usage on stderr is a named error",
			pkg.ScriptResult{ExitCode: 2, Stderr: "❌ usage: close-worker.py <session-id>\n"},
			managerfleet.CloseErrorToken, "❌ usage: close-worker.py <session-id>"),
		Entry("a silent failure is a named error",
			pkg.ScriptResult{ExitCode: 1},
			managerfleet.CloseErrorToken, "close-worker.py exited without a reason"),
	)

	It("returns an error when close-worker.py could not run", func() {
		scripts := &fakeScripts{err: stderrors.New("exec: python3 not found")}
		closer := managerfleet.NewScriptCloser(scripts, "python3", "/scripts/close-worker.py")

		_, _, err := closer.Close(ctx, "s-wait")

		Expect(err).NotTo(BeNil())
	})

	It("defers through vault-cli with the kind's own verb and the full instant", func() {
		commands := &fakeCommands{}
		wake := time.Date(2099, 1, 15, 16, 30, 0, 0, time.UTC)

		err := managerfleet.NewVaultCLIDeferrer(commands).Defer(ctx, row, wake)

		Expect(err).To(BeNil())
		Expect(commands.runs).To(Equal([][]string{{
			"vault-cli", "--vault", "test-vault", "goal", "defer", "--", "Waiting Goal",
			"2099-01-15T16:30:00Z",
		}}))
	})

	It("restores a previous date verbatim and clears when there was none", func() {
		commands := &fakeCommands{}
		deferrer := managerfleet.NewVaultCLIDeferrer(commands)
		topic := row
		topic.Kind, topic.Subject = "topic", "Some Topic"

		Expect(deferrer.Restore(ctx, row, "2026-11-01")).To(Succeed())
		Expect(deferrer.Restore(ctx, topic, "")).To(Succeed())

		Expect(commands.runs).To(Equal([][]string{
			{"vault-cli", "--vault", "test-vault", "goal", "defer", "--", "Waiting Goal", "2026-11-01"},
			{"vault-cli", "--vault", "test-vault", "topic", "clear", "--", "Some Topic", "defer_date"},
		}))
	})

	It("reads the subject's defer_date, trimmed, with the subject after a `--`", func() {
		commands := &fakeCommands{out: []byte("2026-12-24T00:00:00Z\n")}

		value, err := managerfleet.NewVaultCLIDeferrer(commands).Read(ctx, row)

		Expect(err).To(BeNil())
		Expect(value).To(Equal("2026-12-24T00:00:00Z"))
		Expect(commands.runs).To(Equal([][]string{
			{"vault-cli", "--vault", "test-vault", "goal", "get", "--", "Waiting Goal", "defer_date"},
		}))
	})

	It("reports a failed restore", func() {
		deferrer := managerfleet.NewVaultCLIDeferrer(&fakeCommands{err: stderrors.New("exit 1")})

		Expect(deferrer.Restore(ctx, row, "")).NotTo(Succeed())
		Expect(deferrer.Restore(ctx, row, "2026-11-01")).NotTo(Succeed())
	})

	It("posts the card as an ack for the manager's session", func() {
		scripts := &fakeScripts{}
		poster := managerfleet.NewScriptCardPoster(scripts, "python3", "/scripts/attention-ask.py")

		err := poster.Post(ctx, managerfleet.ParkCard{
			DedupKey: "manager-park-goal--waiting-goal-abc", Payload: "parked 3 times", SessionID: "s-wait",
		})

		Expect(err).To(BeNil())
		Expect(scripts.runs).To(Equal([]scriptRun{{
			name: "python3",
			args: []string{
				"/scripts/attention-ask.py", "post",
				"--dedup-key", "manager-park-goal--waiting-goal-abc",
				"--payload", "parked 3 times",
				"--mechanism", "ack",
				"--producer-id", "s-wait",
				"--producer-kind", "manager",
			},
		}}))
	})

	It("reports a card the board refused", func() {
		scripts := &fakeScripts{result: pkg.ScriptResult{ExitCode: 2, Stdout: "REFUSED: no store\n"}}
		poster := managerfleet.NewScriptCardPoster(scripts, "python3", "/scripts/attention-ask.py")

		err := poster.Post(ctx, managerfleet.ParkCard{DedupKey: "k", Payload: "p", SessionID: "s"})

		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("REFUSED: no store"))
	})
})

// hangingPane is a terminal whose screen read never returns on its own: it waits
// for its context, as a hung `wezterm cli get-text` would.
type hangingPane struct {
	*fakePane
}

func (p hangingPane) Text(ctx context.Context, _ string) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

// hangingCloser is a close-worker.py that never finishes on its own. entered is
// closed when the close starts; release lets it finish as a clean close.
type hangingCloser struct {
	entered chan struct{}
	release chan struct{}
}

func (c *hangingCloser) Close(ctx context.Context, _ string) (string, string, error) {
	close(c.entered)
	select {
	case <-c.release:
		return "", "", nil
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

var _ = Describe("the bounds on a drive and a park", func() {
	ctx := context.Background()

	// The steps before the send run with the slot held. A hung one must end by
	// itself, or every later drive and park queues behind it for good.
	It("cuts a drive whose screen read hangs, and frees the slot", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		driver.Pane = hangingPane{pane}
		driver.Timeout = 300 * time.Millisecond

		started := time.Now()
		result, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(time.Since(started)).To(BeNumerically("<", 10*time.Second))
		// The read was cut, so the screen is unread: the guard refuses, nothing is typed.
		Expect(result.Result).To(Equal(pkg.VerdictErrorUnreadable))
		Expect(pane.sent).To(BeEmpty())

		// The slot is free again: the same driver drives once the terminal answers.
		driver.Pane = pane
		retried, err := driver.Drive(ctx, "s-wait")
		Expect(err).To(BeNil())
		Expect(retried.Result).To(Equal(managerfleet.DriveDelivered))
	})

	It("refuses a drive whose bound has already passed before the census", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		driver.Timeout = time.Nanosecond

		_, err := driver.Drive(ctx, "s-wait")

		Expect(err).NotTo(BeNil())
		Expect(pane.sent).To(BeEmpty())
	})

	// A park contains the close, which is allowed minutes. Past the park's own bound
	// the close is cut, and the restore — on a context of its own — still runs.
	It("cuts a park whose close hangs, and still restores the defer_date", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.parker.Closer = &hangingCloser{entered: make(chan struct{}), release: make(chan struct{})}
		rig.parker.Timeout = 300 * time.Millisecond

		started := time.Now()
		result := rig.park("s-wait", nil)

		Expect(time.Since(started)).To(BeNumerically("<", 10*time.Second))
		Expect(result.Result).To(Equal(managerfleet.ParkRefusedCloseUnrunnable))
		Expect(result.Detail).To(ContainSubstring("deadline exceeded"))
		Expect(rig.defers.deferred).To(HaveLen(1))
		Expect(rig.defers.restored).To(Equal([]string{""}))
		// The restore was not handed the deadline that had just passed.
		Expect(rig.defers.restoreCtxErrs).To(Equal([]error{nil}))
	})

	// One drive or one park at a time: a drive must not type into a manager a park
	// is closing.
	It("holds a drive out while a park is in progress, on the one shared slot", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		closer := &hangingCloser{entered: make(chan struct{}), release: make(chan struct{})}
		rig.parker.Closer = closer
		parked := make(chan managerfleet.ParkResult, 1)
		go func() {
			defer GinkgoRecover()
			parked <- rig.park("s-wait", nil)
		}()
		Eventually(closer.entered, 10*time.Second).Should(BeClosed())

		queued, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		_, err := rig.parker.Driver.Drive(queued, "s-wait")

		Expect(err).NotTo(BeNil())
		Expect(err.Error()).To(ContainSubstring("in progress"))
		Expect(rig.pane.sent).To(HaveLen(1))

		close(closer.release)
		var result managerfleet.ParkResult
		Eventually(parked, 10*time.Second).Should(Receive(&result))
		Expect(result.Result).To(Equal(managerfleet.ParkParked))
	})

	// A client that goes away after the subject was deferred must not leave it
	// deferred with its manager open: the close and the record still happen.
	It("finishes a park whose request was cancelled after the checks", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		closer := &hangingCloser{entered: make(chan struct{}), release: make(chan struct{})}
		rig.parker.Closer = closer
		request, cancel := context.WithCancel(ctx)
		parked := make(chan managerfleet.ParkResult, 1)
		go func() {
			defer GinkgoRecover()
			result, err := rig.parker.Park(request, "s-wait", nil)
			Expect(err).To(BeNil())
			parked <- result
		}()
		Eventually(closer.entered, 10*time.Second).Should(BeClosed())

		cancel()
		Consistently(parked, 200*time.Millisecond).ShouldNot(Receive())
		close(closer.release)

		var result managerfleet.ParkResult
		Eventually(parked, 10*time.Second).Should(Receive(&result))
		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(rig.defers.restored).To(BeEmpty())
	})
})

var _ = Describe("the census row's subject_defer_date", func() {
	ctx := context.Background()

	DescribeTable("is the subject page's own defer_date, as RFC3339 when it parses",
		func(frontmatter string, expected string) {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			write(filepath.Join(f.vault, "24 Goals", "Waiting Goal.md"),
				"---\nstatus: in_progress\n"+frontmatter+"---\n")

			report, err := f.census().Run(ctx)

			Expect(err).To(BeNil())
			Expect(rowFor(report, "s-wait").SubjectDeferDateWire).To(Equal(expected))
		},
		Entry("empty when the page carries none", "", ""),
		Entry("a bare date as local midnight", "defer_date: \"2026-12-24\"\n",
			time.Date(2026, 12, 24, 0, 0, 0, 0, time.Local).Format(time.RFC3339)),
		Entry("an instant as written", "defer_date: 2026-12-24T16:00:00+01:00\n",
			"2026-12-24T16:00:00+01:00"),
		Entry("an unreadable value as written", "defer_date: next week\n", "next week"),
	)

	It("is empty for an UNRESOLVED row and independent of the wake", func() {
		f := newFleet()
		f.manager("s-ghost", "goal", "Ghost Goal", testVault)
		f.waitingGoal("s-wait", "Waiting Goal")

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		Expect(rowFor(report, "s-ghost").SubjectDeferDateWire).To(BeEmpty())
		// A wait row shows the wake a park WOULD write while its page has no date.
		Expect(rowFor(report, "s-wait").Wake).NotTo(BeEmpty())
		Expect(rowFor(report, "s-wait").SubjectDeferDateWire).To(BeEmpty())
	})
})

var _ = Describe("a park of a subject that already carries a defer date", func() {
	// futureGoal is the waiting goal with its own page deferred to date.
	futureGoal := func(date string) *parkRig {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		write(filepath.Join(f.vault, "24 Goals", "Waiting Goal.md"),
			"---\nstatus: in_progress\ndefer_date: "+date+"\n---\n")
		rig := newParkRig(f)
		rig.drive("s-wait")
		return rig
	}

	// Never overwrite or shorten a date somebody set: it is the wake, whatever the
	// request says, and it is further out than the cap would allow a new one.
	It("keeps the date, writes none, and parks until it", func() {
		rig := futureGoal("2099-06-01")
		requested := censusNow.Add(2 * time.Hour)

		result := rig.park("s-wait", &requested)

		existing := time.Date(2099, 6, 1, 0, 0, 0, 0, time.Local)
		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.Wake).To(Equal(existing.Format(time.RFC3339)))
		Expect(result.Detail).To(Equal("kept the subject's existing defer date 2099-06-01"))
		Expect(rig.defers.deferred).To(BeEmpty())
		Expect(rig.closer.closed).To(Equal([]string{"s-wait"}))
		// No write, so no pending record was ever needed.
		_, statErr := os.Stat(pendingPath(rig.f, "goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	It("has nothing to restore when the close is refused", func() {
		rig := futureGoal("2099-06-01")
		rig.closer.refusal = "busy-target"
		rig.closer.detail = "mid-turn"

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal("refused:busy-target"))
		Expect(result.Detail).To(ContainSubstring("nothing to restore"))
		Expect(rig.defers.deferred).To(BeEmpty())
		Expect(rig.defers.restored).To(BeEmpty())
	})

	It("applies the 60-minute floor to the kept date too", func() {
		rig := futureGoal(censusNow.Add(30 * time.Minute).Format(time.RFC3339))

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkSkipShortWait))
		rig.untouched()
	})
})

var _ = Describe("the park's wake", func() {
	ctx := context.Background()

	It("is the earliest date the waits name when it is inside the cap", func() {
		f := newFleet()
		f.goal("Near Goal", "in_progress")
		f.task("Near Task", "Near Goal",
			"status: in_progress\nphase: execution\ndefer_date: \"2026-12-02\"\n")
		f.manager("s-near", "goal", "Near Goal", testVault)
		rig := newParkRig(f)
		rig.drive("s-near")

		result := rig.park("s-near", nil)

		near := time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local)
		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.Wake).To(Equal(near.Format(time.RFC3339)))
		Expect(result.Detail).To(Equal("deferred to the earliest date its waits name"))
	})

	It("refuses a requested wake more than seven days ahead as malformed", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		inside := censusNow.Add(managerfleet.MaxParkWait).Format(time.RFC3339)
		outside := censusNow.Add(managerfleet.MaxParkWait + time.Minute).Format(time.RFC3339)

		_, err := rig.parker.Serve(ctx, []byte(`{"session_id":"s-wait","wake":"`+outside+`"}`))
		Expect(stderrors.Is(err, pkg.ErrInvalidManagerRequest)).To(BeTrue())
		rig.untouched()

		body, err := rig.parker.Serve(ctx, []byte(`{"session_id":"s-wait","wake":"`+inside+`"}`))
		Expect(err).To(BeNil())
		Expect(string(body)).To(ContainSubstring(`"result":"parked"`))
	})
})

var _ = Describe("a defer that reports failure", func() {
	failingRig := func() *parkRig {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.defers.deferErr = stderrors.New("signal: killed")
		return rig
	}

	It("reads the date back and undoes nothing when it did not change", func() {
		rig := failingRig()

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkRefusedDeferFailed))
		Expect(rig.defers.reads).To(Equal(1))
		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.closer.closed).To(BeEmpty())
		_, statErr := os.Stat(pendingPath(rig.f, "goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	// vault-cli killed by the deadline AFTER it wrote: the failure is real and so is
	// the date on the page.
	It("restores when the date was written all the same", func() {
		rig := failingRig()
		rig.defers.deferWritesAnyway = true

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkRefusedDeferFailed))
		Expect(rig.defers.restored).To(Equal([]string{""}))
		Expect(rig.defers.page).To(BeEmpty())
		Expect(rig.closer.closed).To(BeEmpty())
	})

	It("restores when the date cannot be read back", func() {
		rig := failingRig()
		rig.defers.readErr = stderrors.New("vault-cli exited 1")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkRefusedDeferFailed))
		Expect(rig.defers.restored).To(Equal([]string{""}))
	})

	It("is loud, and keeps the pending record, when that restore fails", func() {
		rig := failingRig()
		rig.defers.deferWritesAnyway = true
		rig.defers.restoreErr = stderrors.New("vault-cli exited 1")

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal("refused:defer-failed; restore-failed"))
		Expect(result.Detail).To(HavePrefix("RESTORE FAILED"))
		_, statErr := os.Stat(pendingPath(rig.f, "goal", "Waiting Goal"))
		Expect(statErr).To(BeNil())
	})
})

func pendingPath(f *fleet, kind, subject string) string {
	path, err := managerfleet.ParkPendingPath(context.Background(), f.state, kind, subject)
	Expect(err).To(BeNil())
	return path
}

// statCloser is a close-worker.py that looks for a file at the moment it runs.
type statCloser struct {
	path    string
	present bool
}

func (c *statCloser) Close(context.Context, string) (string, string, error) {
	_, err := os.Stat(c.path)
	c.present = err == nil
	return "", "", nil
}

var _ = Describe("the pending park record", func() {
	ctx := context.Background()

	It("exists across the close and is removed once the park is settled", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		closer := &statCloser{path: pendingPath(f, "goal", "Waiting Goal")}
		rig.parker.Closer = closer

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(closer.present).To(BeTrue())
		_, statErr := os.Stat(closer.path)
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	It("is removed after a refused close whose restore succeeded", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.closer.refusal = "busy-target"

		rig.park("s-wait", nil)

		_, statErr := os.Stat(pendingPath(f, "goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	// pendingWake is the wake the interrupted park wrote; pendingStart is well
	// before the pinned clock, so the record is older than any park can run.
	const (
		pendingWake  = "2026-12-01T00:00:00Z"
		pendingStart = "2026-11-28T00:00:00Z"
	)

	// pending writes the record a park that died between its two writes leaves.
	pending := func(f *fleet, sessionID, vault, wake, started string) {
		write(pendingPath(f, "goal", "Waiting Goal"), fmt.Sprintf(
			`{"session_id":%q,"previous_defer_date":"","wake":%q,"started_at":%q,`+
				`"kind":"goal","subject":"Waiting Goal","vault":%q}`,
			sessionID, wake, started, vault))
	}

	// interrupted is the case the record exists for: an old record of this family,
	// its manager still live, and the page still carrying exactly the wake it wrote.
	interrupted := func() *parkRig {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.defers.page = pendingWake
		pending(f, "s-wait", testVault, pendingWake, pendingStart)
		return rig
	}

	recordExists := func(f *fleet) bool {
		_, err := os.Stat(pendingPath(f, "goal", "Waiting Goal"))
		return err == nil
	}

	It("is reconciled by the next park of the subject: the date is put back and it says so", func() {
		rig := interrupted()

		result := rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(Equal([]string{""}))
		Expect(result.Detail).To(ContainSubstring("never closed session s-wait"))
		Expect(result.Detail).To(ContainSubstring("its defer_date was put back"))
		// The call then answers as any other: this manager was not driven.
		Expect(result.Result).To(Equal(managerfleet.ParkSkipNotDriven))
		Expect(recordExists(rig.f)).To(BeFalse())
	})

	// The session is gone: the close succeeded and only the record was left behind.
	It("is just removed when its session is gone", func() {
		rig := interrupted()
		pending(rig.f, "s-closed-long-ago", testVault, pendingWake, pendingStart)

		result := rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.defers.reads).To(Equal(0))
		Expect(result.Detail).NotTo(ContainSubstring("never closed"))
		Expect(recordExists(rig.f)).To(BeFalse())
	})

	// A date that is not the wake this park wrote is one somebody set since. It is
	// not this park's to undo.
	DescribeTable("is dropped, with no write, when the page is not this park's to undo",
		func(page string) {
			rig := interrupted()
			rig.defers.page = page

			result := rig.park("s-wait", nil)

			Expect(rig.defers.restored).To(BeEmpty())
			Expect(rig.defers.page).To(Equal(page))
			Expect(result.Detail).NotTo(ContainSubstring("put back"))
			Expect(recordExists(rig.f)).To(BeFalse())
		},
		Entry("the operator set another date", "2026-12-24"),
		Entry("the date was cleared", ""),
	)

	// The tick resumes a parked manager under the SAME session id. A correctly
	// parked and resumed subject whose record removal failed therefore looks live —
	// but its wake has passed, and clearing its page would undo nothing real.
	It("is dropped, with no write, for a parked-then-resumed session whose wake has passed", func() {
		rig := interrupted()
		passed := censusNow.Add(-time.Hour).Format(time.RFC3339)
		rig.defers.page = passed
		pending(rig.f, "s-wait", testVault, passed, pendingStart)

		rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.defers.page).To(Equal(passed))
		Expect(recordExists(rig.f)).To(BeFalse())
	})

	// The state directory is the machine's; the slot is one daemon's. Another
	// family's record may be a park that daemon is in the middle of.
	It("is left untouched when it is another vault family's", func() {
		rig := interrupted()
		pending(rig.f, "s-wait", "other-personal", pendingWake, pendingStart)
		lines := []string{}

		rig.parker.ReconcilePending(ctx, func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		})
		rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.defers.reads).To(Equal(0))
		Expect(recordExists(rig.f)).To(BeTrue())
		Expect(lines).To(HaveLen(1))
		Expect(lines[0]).To(ContainSubstring("left untouched"))
	})

	// Younger than one park can run: a park may be between its defer and its close.
	It("is left untouched while it is young enough to be a park in flight", func() {
		rig := interrupted()
		pending(rig.f, "s-wait", testVault, pendingWake,
			censusNow.Add(-time.Minute).Format(time.RFC3339))

		rig.parker.ReconcilePending(ctx, func(string, ...any) {})
		rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.defers.reads).To(Equal(0))
		Expect(recordExists(rig.f)).To(BeTrue())

		// Past the park's bound it is no longer in flight.
		rig.parker.Timeout = 30 * time.Second
		rig.parker.ReconcilePending(ctx, func(string, ...any) {})
		Expect(rig.defers.restored).To(Equal([]string{""}))
		Expect(recordExists(rig.f)).To(BeFalse())
	})

	// A request for another family's manager is refused before anything of that
	// vault is read or written — the pending record included.
	It("is not reconciled by a park request the family rule refuses", func() {
		rig := interrupted()
		rig.parker.Driver.OwnVault = pkg.DaemonVault{Name: "other-personal"}

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkRefusedOtherFamily))
		Expect(rig.defers.restored).To(BeEmpty())
		Expect(rig.defers.reads).To(Equal(0))
		Expect(recordExists(rig.f)).To(BeTrue())
	})

	It("is reconciled once at daemon start, logging what it did", func() {
		rig := interrupted()
		lines := []string{}

		rig.parker.ReconcilePending(ctx, func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		})

		Expect(rig.defers.restored).To(Equal([]string{""}))
		Expect(lines).To(HaveLen(1))
		Expect(lines[0]).To(ContainSubstring("goal--waiting-goal.park-pending.json"))
		Expect(lines[0]).To(ContainSubstring("never closed session s-wait"))
		Expect(recordExists(rig.f)).To(BeFalse())
	})

	It("keeps the record at daemon start when the restore fails", func() {
		rig := interrupted()
		rig.defers.restoreErr = stderrors.New("vault-cli exited 1")
		lines := []string{}

		rig.parker.ReconcilePending(ctx, func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		})

		Expect(lines).To(HaveLen(1))
		Expect(lines[0]).To(ContainSubstring("record kept"))
		Expect(recordExists(rig.f)).To(BeTrue())
	})

	It("keeps the record when the page cannot be read", func() {
		rig := interrupted()
		rig.defers.readErr = stderrors.New("vault-cli exited 1")

		result := rig.park("s-wait", nil)

		Expect(rig.defers.restored).To(BeEmpty())
		Expect(result.Detail).To(ContainSubstring("could not be settled"))
		Expect(recordExists(rig.f)).To(BeTrue())
	})

	// A park that completed must not be silent about a record it left behind.
	It("says so when a successful park cannot remove its record", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		rig := newParkRig(f)
		rig.drive("s-wait")
		rig.parker.Closer = &jammingCloser{path: pendingPath(f, "goal", "Waiting Goal")}

		result := rig.park("s-wait", nil)

		Expect(result.Result).To(Equal(managerfleet.ParkParked))
		Expect(result.Detail).To(ContainSubstring(
			"the pending park record could not be removed after two attempts"))
	})
})

// jammingCloser is a close-worker.py that closes, and leaves the pending record's
// path as a non-empty directory, so the record cannot be removed.
type jammingCloser struct {
	path string
}

func (c *jammingCloser) Close(context.Context, string) (string, string, error) {
	Expect(os.Remove(c.path)).To(Succeed())
	Expect(os.MkdirAll(filepath.Join(c.path, "jam"), 0o700)).To(Succeed())
	return "", "", nil
}
