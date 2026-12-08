// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// The screens the fake pane shows. The pane guard is the real one; only the
// terminal behind it is faked.
const (
	// idleScreen is a finished turn over an empty composer.
	idleScreen = "⏺ Done.\n\n❯ \n"
	// waitingScreen is a manager at rest on a machine wait — the drive's ordinary
	// target.
	waitingScreen = "\U0001f7e1 WAITING\n\U0001f464 You:    nothing\n⏰ Ends:   the deploy finishing\n\n❯ \n"
	// busyScreen is a pane mid-turn.
	busyScreen = "✻ Thinking… (12s · esc to interrupt)\n\n❯ \n"
	// askingScreen is a pane whose closer asks the operator.
	askingScreen = "\U0001f464 You:    review: the plan — reply go\n\n❯ \n"
)

// fakePane is the terminal behind the drive: one pane, one screen, and a record
// of every line typed.
type fakePane struct {
	pane    string
	joinErr error
	screen  string
	textErr error
	sendErr error
	// hang makes a send block until its context is done, as a hung terminal
	// command does.
	hang bool
	// sendDelay holds a send open, so a concurrent drive has time to overlap it.
	sendDelay time.Duration
	// onSend runs inside a send, before the line is recorded as typed.
	onSend func()
	// sendCtxErr is the state of the context the last send was handed, read after
	// onSend ran.
	sendCtxErr error

	mu   sync.Mutex
	sent []string
}

func (p *fakePane) PaneFor(context.Context, int) (string, error) {
	return p.pane, p.joinErr
}

func (p *fakePane) Text(context.Context, string) (string, error) {
	return p.screen, p.textErr
}

func (p *fakePane) Send(ctx context.Context, _ string, line string) error {
	if p.sendErr != nil {
		return p.sendErr
	}
	if p.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	time.Sleep(p.sendDelay)
	if p.onSend != nil {
		p.onSend()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sendCtxErr = ctx.Err()
	p.sent = append(p.sent, line)
	return nil
}

func pinnedClock() libtime.CurrentDateTimeGetter {
	return libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
		return libtime.DateTime(censusNow)
	})
}

// driver builds the real Driver over the fixture machine and a fake terminal.
func (f *fleet) driver(pane *fakePane) *managerfleet.Driver {
	return &managerfleet.Driver{
		Census:   f.census(),
		Registry: f.registry(),
		Pane:     pane,
		OwnVault: pkg.DaemonVault{Name: testVault},
		Now:      pinnedClock(),
	}
}

// waitingGoal files a goal whose one open task is deferred, and its manager: a
// WAIT-EXTERNAL row.
func (f *fleet) waitingGoal(sessionID, goal string) {
	f.goal(goal, "in_progress")
	f.task(goal+" Task", goal,
		"status: in_progress\nphase: execution\ndefer_date: \"2099-01-01\"\n")
	f.manager(sessionID, "goal", goal, testVault)
}

func (f *fleet) ledgerPath(kind, subject string) string {
	path, err := managerfleet.DriveLedgerPath(context.Background(), f.state, kind, subject)
	Expect(err).To(BeNil())
	return path
}

var _ = Describe("Driver", func() {
	ctx := context.Background()

	It("drives a waiting manager in an unseen state and records it", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: waitingScreen}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
		Expect(result.SessionID).To(Equal("s-wait"))
		Expect(result.Subject).To(Equal("Waiting Goal"))
		Expect(result.Kind).To(Equal("goal"))
		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(result.StateKey).To(MatchRegexp(`^[0-9a-f]{64}$`))
		Expect(pane.sent).To(Equal([]string{"/unblock"}))

		record, found, err := managerfleet.ReadDriveRecord(ctx, f.ledgerPath("goal", "Waiting Goal"))
		Expect(err).To(BeNil())
		Expect(found).To(BeTrue())
		Expect(record).To(Equal(managerfleet.DriveRecord{
			StateKey:  result.StateKey,
			DrivenAt:  censusNow.Format(time.RFC3339),
			SessionID: "s-wait",
			Line:      "/unblock",
		}))

		// The census now reports the row as driven, under the same key.
		report, err := f.census().Run(ctx)
		Expect(err).To(BeNil())
		Expect(rowFor(report, "s-wait").Driven).To(BeTrue())
		Expect(rowFor(report, "s-wait").StateKey).To(Equal(result.StateKey))
	})

	It("does not drive the same state twice", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		first, err := driver.Drive(ctx, "s-wait")
		Expect(err).To(BeNil())
		Expect(first.Result).To(Equal(managerfleet.DriveDelivered))

		second, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(second.Result).To(Equal(managerfleet.DriveSkipAlreadyDriven))
		Expect(second.StateKey).To(Equal(first.StateKey))
		Expect(pane.sent).To(HaveLen(1))
	})

	It("drives again once the state has moved", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		first, err := driver.Drive(ctx, "s-wait")
		Expect(err).To(BeNil())
		// A second open task: still WAIT-EXTERNAL, but not the state that was driven.
		f.task("Another Task", "Waiting Goal", "status: backlog\nphase: todo\n")

		second, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(second.Result).To(Equal(managerfleet.DriveDelivered))
		Expect(second.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(second.StateKey).NotTo(Equal(first.StateKey))
		Expect(pane.sent).To(HaveLen(2))
	})

	// An unverified send may not have landed. Recording it would leave the manager
	// undriven in a state the ledger calls driven, for good.
	It("refuses an unverified send and writes no ledger record", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{
			pane: "42", screen: idleScreen,
			sendErr: stderrors.New("pane 42 never showed the message as submitted"),
		}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedUnverifiedSend))
		Expect(result.Detail).To(ContainSubstring("never showed the message as submitted"))
		_, statErr := os.Stat(f.ledgerPath("goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())

		// The next call, with a pane that takes the line, drives.
		pane.sendErr = nil
		retried, err := f.driver(pane).Drive(ctx, "s-wait")
		Expect(err).To(BeNil())
		Expect(retried.Result).To(Equal(managerfleet.DriveDelivered))
	})

	DescribeTable("skips a manager that is not waiting",
		func(arrange func(f *fleet), bucket managerfleet.Bucket) {
			f := newFleet()
			arrange(f)
			pane := &fakePane{pane: "42", screen: idleScreen}

			result, err := f.driver(pane).Drive(ctx, "s-busy")

			Expect(err).To(BeNil())
			Expect(result.Result).To(Equal(managerfleet.DriveSkipNotWaitBucket))
			Expect(result.Bucket).To(Equal(bucket))
			Expect(pane.sent).To(BeEmpty())
		},
		Entry("a WORKING manager",
			func(f *fleet) {
				f.goal("Busy Goal", "in_progress")
				f.task("Ready Task", "Busy Goal", "status: next\nphase: planning\n")
				f.manager("s-busy", "goal", "Busy Goal", testVault)
			},
			managerfleet.BucketWorking),
		Entry("a READY-CLOSE manager",
			func(f *fleet) {
				f.goal("Busy Goal", "completed")
				f.manager("s-busy", "goal", "Busy Goal", testVault)
			},
			managerfleet.BucketReadyClose),
	)

	// Every other wake refuses a stood-down subject (`skip:stopped`). The drive
	// admits it: a stand-down over runnable work is a WAIT-OPERATOR row, and the
	// drive is how its manager says what the operator has to release.
	It("admits a stood-down subject", func() {
		f := newFleet()
		f.goal("Stopped Goal", "in_progress")
		f.task("Stopped Task", "Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-stopped", "goal", "Stopped Goal", testVault)
		write(filepath.Join(f.state, "goal--stopped-goal.stopped"), "")
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-stopped")

		Expect(err).To(BeNil())
		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
		Expect(pane.sent).To(Equal([]string{"/unblock"}))
	})

	It("still refuses a subject that is date-gated asleep", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		write(filepath.Join(f.state, "goal--waiting-goal.sleeping"),
			censusNow.Add(time.Hour).Format(time.RFC3339))
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(pkg.VerdictSkipSleeping))
		Expect(pane.sent).To(BeEmpty())
	})

	// The stand-down is admitted, the sleep is not: a subject that is both is
	// asleep. The sleep marker is read for a stood-down row too.
	It("refuses a stood-down subject that is also date-gated asleep", func() {
		f := newFleet()
		f.goal("Stopped Goal", "in_progress")
		f.task("Stopped Task", "Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-stopped", "goal", "Stopped Goal", testVault)
		write(filepath.Join(f.state, "goal--stopped-goal.stopped"), "")
		write(filepath.Join(f.state, "goal--stopped-goal.sleeping"),
			censusNow.Add(time.Hour).Format(time.RFC3339))
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-stopped")

		Expect(err).To(BeNil())
		Expect(result.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(result.Result).To(Equal(pkg.VerdictSkipSleeping))
		Expect(pane.sent).To(BeEmpty())
		_, statErr := os.Stat(f.ledgerPath("goal", "Stopped Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	// A sleep marker that cannot be read leaves the sleep unknown, so the drive
	// fails closed and names the cause.
	It("refuses a stood-down subject whose sleep marker cannot be read", func() {
		f := newFleet()
		f.goal("Stopped Goal", "in_progress")
		f.task("Stopped Task", "Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-stopped", "goal", "Stopped Goal", testVault)
		write(filepath.Join(f.state, "goal--stopped-goal.stopped"), "")
		// A directory where the marker file belongs: it exists and cannot be read.
		Expect(os.Mkdir(filepath.Join(f.state, "goal--stopped-goal.sleeping"), 0o700)).To(Succeed())
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-stopped")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedSubjectStateUnreadable))
		Expect(result.Detail).To(ContainSubstring("read sleep marker"))
		Expect(pane.sent).To(BeEmpty())
		_, statErr := os.Stat(f.ledgerPath("goal", "Stopped Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	// A row that is not stood down fails closed one check earlier: the census reads
	// the same marker, cannot, and reports the row UNRESOLVED. Only a stood-down row
	// gets past the census with its sleep unread, which is what the drive's own
	// read (`refused:subject-state-unreadable`) is for.
	It("refuses a subject that is not stood down when its sleep marker cannot be read", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		Expect(os.Mkdir(filepath.Join(f.state, "goal--waiting-goal.sleeping"), 0o700)).To(Succeed())
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Bucket).To(Equal(managerfleet.BucketUnresolved))
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedUnresolved))
		Expect(result.Detail).To(ContainSubstring("read sleep marker"))
		Expect(pane.sent).To(BeEmpty())
		_, statErr := os.Stat(f.ledgerPath("goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	// A send detached from the request still ends: a hung terminal command must
	// not hold the drive for good. A timed-out send is an unverified one.
	It("gives up a send that hangs and writes no ledger record", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen, hang: true}
		driver := f.driver(pane)
		driver.SendTimeout = 50 * time.Millisecond
		done := make(chan managerfleet.DriveResult, 1)
		go func() {
			defer GinkgoRecover()
			result, err := driver.Drive(ctx, "s-wait")
			Expect(err).To(BeNil())
			done <- result
		}()

		var result managerfleet.DriveResult
		Eventually(done, 5*time.Second).Should(Receive(&result))

		Expect(result.Result).To(Equal(managerfleet.DriveRefusedUnverifiedSend))
		Expect(result.Detail).To(ContainSubstring("deadline exceeded"))
		_, statErr := os.Stat(f.ledgerPath("goal", "Waiting Goal"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())

		// The drive is free again: the next call is not parked behind the hung one.
		pane.hang = false
		retried, err := driver.Drive(ctx, "s-wait")
		Expect(err).To(BeNil())
		Expect(retried.Result).To(Equal(managerfleet.DriveDelivered))
	})

	// A request queued behind a drive in progress stops waiting when its own
	// context ends, and types nothing.
	It("stops queueing when the queued request is cancelled", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		started := make(chan struct{})
		finish := make(chan struct{})
		pane := &fakePane{pane: "42", screen: idleScreen, onSend: func() {
			close(started)
			<-finish
		}}
		driver := f.driver(pane)
		first := make(chan managerfleet.DriveResult, 1)
		go func() {
			defer GinkgoRecover()
			result, err := driver.Drive(ctx, "s-wait")
			Expect(err).To(BeNil())
			first <- result
		}()
		Eventually(started, 5*time.Second).Should(BeClosed())
		queuedCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()

		_, err := driver.Drive(queuedCtx, "s-wait")

		Expect(stderrors.Is(err, context.DeadlineExceeded)).To(BeTrue())
		close(finish)
		var result managerfleet.DriveResult
		Eventually(first, 5*time.Second).Should(Receive(&result))
		Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
		Expect(pane.sent).To(Equal([]string{"/unblock"}))
	})

	// Two requests for one manager: the second reads the ledger only after the
	// first wrote it, so the line is typed once.
	It("types once when two drives of the same manager run concurrently", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen, sendDelay: 100 * time.Millisecond}
		driver := f.driver(pane)
		results := make([]managerfleet.DriveResult, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				results[i], errs[i] = driver.Drive(ctx, "s-wait")
			}()
		}
		wg.Wait()

		Expect(errs[0]).To(BeNil())
		Expect(errs[1]).To(BeNil())
		Expect(pane.sent).To(Equal([]string{"/unblock"}))
		Expect([]string{results[0].Result, results[1].Result}).To(ConsistOf(
			managerfleet.DriveDelivered, managerfleet.DriveSkipAlreadyDriven))
	})

	// A client that disconnects once the line is typed must not stop the confirm
	// or the ledger write: an unrecorded send is typed again by the next call.
	It("records a send whose request was cancelled after the line was typed", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		requestCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		pane := &fakePane{pane: "42", screen: idleScreen, onSend: cancel}

		result, err := f.driver(pane).Drive(requestCtx, "s-wait")

		Expect(err).To(BeNil())
		Expect(requestCtx.Err()).NotTo(BeNil())
		Expect(pane.sendCtxErr).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
		Expect(result.Detail).NotTo(ContainSubstring("ledger was not written"))
		_, found, err := managerfleet.ReadDriveRecord(ctx, f.ledgerPath("goal", "Waiting Goal"))
		Expect(err).To(BeNil())
		Expect(found).To(BeTrue())
	})

	DescribeTable("returns the pane guard's verdict verbatim and types nothing",
		func(pane *fakePane, verdict string) {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			pane.pane = "42"

			result, err := f.driver(pane).Drive(ctx, "s-wait")

			Expect(err).To(BeNil())
			Expect(result.Result).To(Equal(verdict))
			Expect(pane.sent).To(BeEmpty())
			_, statErr := os.Stat(f.ledgerPath("goal", "Waiting Goal"))
			Expect(os.IsNotExist(statErr)).To(BeTrue())
		},
		Entry("a pane mid-turn", &fakePane{screen: busyScreen}, pkg.VerdictSkipSpinner),
		Entry("a pane asking the operator", &fakePane{screen: askingScreen}, pkg.VerdictSkipOperatorAsk),
		Entry("a pane with typed text in the composer",
			&fakePane{screen: "⏺ Done.\n\n❯ half a thought\n"}, pkg.VerdictSkipComposerNotEmpty),
		Entry("a pane with no composer", &fakePane{screen: "⏺ Done.\n"}, pkg.VerdictSkipNoComposer),
		Entry("a pane that cannot be read",
			&fakePane{textErr: stderrors.New("wezterm is gone")}, pkg.VerdictErrorUnreadable),
	)

	It("skips a manager with no pane", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveSkipNoPane))
		Expect(pane.sent).To(BeEmpty())
	})

	It("refuses when the pane join fails, rather than reading it as no pane", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{joinErr: stderrors.New("wezterm cli list failed")}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedPaneUnreadable))
	})

	It("refuses a session the census has no row for", func() {
		f := newFleet()
		f.session("s-worker", "a worker", os.Getpid())
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-worker")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedUnknownSession))
		Expect(result.SessionID).To(Equal("s-worker"))
		Expect(pane.sent).To(BeEmpty())
	})

	It("refuses an UNRESOLVED manager", func() {
		f := newFleet()
		f.manager("s-ghost", "goal", "Ghost Goal", testVault)
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-ghost")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedUnresolved))
		Expect(result.StateKey).To(BeEmpty())
		Expect(result.Detail).To(ContainSubstring("does not resolve"))
		Expect(pane.sent).To(BeEmpty())
	})

	// The daemon's one family rule: a manager of another vault family belongs to
	// another daemon.
	It("refuses a manager of another vault family", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		driver.OwnVault = pkg.DaemonVault{Name: "other-personal"}

		result, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedOtherFamily))
		Expect(pane.sent).To(BeEmpty())
	})

	It("drives a manager of a sibling vault in its own family", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		driver.OwnVault = pkg.DaemonVault{Name: "test-other"}

		result, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveDelivered))
	})

	It("refuses when the ledger cannot be read, rather than driving blind", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		write(f.ledgerPath("goal", "Waiting Goal"), `{"state_key":`)
		pane := &fakePane{pane: "42", screen: idleScreen}

		result, err := f.driver(pane).Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(result.Result).To(Equal(managerfleet.DriveRefusedLedgerUnreadable))
		Expect(pane.sent).To(BeEmpty())
	})

	It("types the daemon's configured line", func() {
		f := newFleet()
		f.waitingGoal("s-wait", "Waiting Goal")
		pane := &fakePane{pane: "42", screen: idleScreen}
		driver := f.driver(pane)
		driver.Line = "/supervisor:goal-drive"

		_, err := driver.Drive(ctx, "s-wait")

		Expect(err).To(BeNil())
		Expect(pane.sent).To(Equal([]string{"/supervisor:goal-drive"}))
	})

	Describe("Serve", func() {
		It("answers the documented JSON shape", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			pane := &fakePane{pane: "42", screen: idleScreen}

			body, err := f.driver(pane).Serve(ctx, []byte(`{"session_id":"s-wait"}`))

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
				"result": "delivered",
				"detail": "the only open task is deferred, blocked or held"
			}`))
		})

		// The line is never the caller's: a request that tries to name one is driven
		// with the daemon's.
		It("ignores a line the request tries to pass", func() {
			f := newFleet()
			f.waitingGoal("s-wait", "Waiting Goal")
			pane := &fakePane{pane: "42", screen: idleScreen}

			_, err := f.driver(pane).Serve(ctx,
				[]byte(`{"session_id":"s-wait","line":"rm -rf /"}`))

			Expect(err).To(BeNil())
			Expect(pane.sent).To(Equal([]string{"/unblock"}))
		})

		DescribeTable("refuses a malformed request before anything is typed",
			func(body string) {
				f := newFleet()
				f.waitingGoal("s-wait", "Waiting Goal")
				pane := &fakePane{pane: "42", screen: idleScreen}

				_, err := f.driver(pane).Serve(ctx, []byte(body))

				Expect(stderrors.Is(err, pkg.ErrInvalidManagerRequest)).To(BeTrue())
				Expect(pane.sent).To(BeEmpty())
			},
			Entry("not JSON", `session_id=s-wait`),
			Entry("no session id", `{}`),
			Entry("a blank session id", `{"session_id":"  "}`),
			Entry("a session id of the wrong type", `{"session_id":7}`),
		)
	})
})
