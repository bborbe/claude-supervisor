// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// failingEnqueuer is an inbox that refuses with a fixed error, for the arm where
// the supervisor holds the session and still cannot record the item.
type failingEnqueuer struct{ err error }

func (f failingEnqueuer) Enqueue(context.Context, string, InboxRequest) (InboxItem, bool, error) {
	return InboxItem{}, false, f.err
}

// These specs run the fleet verbs against a REAL supervisor and the real
// run_slash_command delivery path, with a tab fake behind it. That is the point:
// "nothing was typed into a busy tab" is only worth asserting on the fake a real
// pane delivery would have reached.
var _ = ginkgo.Describe("fleet verbs and the inbox", func() {
	const (
		headlessBusy = inboxSessionID
		headlessIdle = "sid-idle"
		tabBusy      = "sid-tab"
	)
	var (
		ctx      context.Context
		f        *inboxFixture
		idle     *child
		idleIn   *recordWriter
		tabs     *fakeTabClient
		registry *reloadRegistry
		deps     ReloadFleetDeps
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		f = newInboxFixture(ctx, RoleManager)
		f.startTurn(ctx)

		idleIn = &recordWriter{}
		idle = &child{
			id:          headlessIdle,
			now:         f.clock,
			stdin:       idleIn,
			subscribers: map[int]chan Event{},
			session:     Session{ID: headlessIdle, State: StateIdle, Mode: SpawnModeHeadless, Role: RoleManager},
		}
		f.sup.sessions[headlessIdle] = idle

		tabs = &fakeTabClient{}
		server := &RosterToolServer{
			Supervisor: f.sup,
			Tabs:       tabs,
			Roster:     &fakeRoster{},
			// The tab has a pane on record, so a pane delivery would be possible —
			// and would show up in tabs.texts.
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: tabBusy, PaneID: "pane-9", Mode: "interactive"},
			}},
			Locks: f.locks,
		}
		registry = &reloadRegistry{
			entries: []RegistryEntry{
				{PID: 10, SessionID: headlessBusy},
				{PID: 11, SessionID: tabBusy},
				{PID: 12, SessionID: headlessIdle},
			},
			status: map[string]*string{
				headlessBusy: statusPtr("busy"),
				tabBusy:      statusPtr("busy"),
				headlessIdle: statusPtr("idle"),
			},
		}
		deps = ReloadFleetDeps{
			Registry: registry,
			Roster:   &reloadRoster{},
			Slash:    NewRosterSlashRunner(server),
			Markers: &reloadMarkers{
				before: time.Unix(100, 0), after: time.Unix(200, 0),
				hasBefore: true, hasAfter: true,
			},
			Inbox:         server.inboxEnqueuer(),
			SettleTimeout: 10 * time.Millisecond,
			PollInterval:  time.Millisecond,
		}
	})

	reloadResults := func() map[string]ReloadResult {
		report, err := ReloadFleet(ctx, deps, nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		results := map[string]ReloadResult{}
		for _, result := range report.Results {
			results[result.SessionID] = result
		}
		return results
	}

	ginkgo.It("says the item was written at once when the registry reads busy but the child is at a boundary", func() {
		// The registry lags the child's own stream: it can still say busy after the
		// supervisor has seen the turn close.
		registry.status[headlessIdle] = statusPtr("busy")

		result := reloadResults()[headlessIdle]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeQueued))
		gomega.Expect(result.Detail).To(gomega.Equal(
			"inbox item " + result.ItemID + " delivered at once (status busy)"))
		gomega.Expect(idleIn.count()).To(gomega.Equal(1), "the item was written to the idle child")
	})

	ginkgo.It("queues the reload for a busy supervisor-held session and names the item", func() {
		result := reloadResults()[headlessBusy]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeQueued))
		gomega.Expect(result.ItemID).NotTo(gomega.BeEmpty())
		gomega.Expect(result.Detail).To(gomega.Equal("inbox item " + result.ItemID + " (status busy)"))
		items, err := f.sup.Inbox(ctx, headlessBusy)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(1))
		gomega.Expect(items[0].ID).To(gomega.Equal(result.ItemID))
		gomega.Expect(items[0].Text).To(gomega.Equal("/reload-plugins"))
		gomega.Expect(items[0].State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.written()).To(gomega.HaveLen(1), "nothing is written into the running turn")
	})

	ginkgo.It("keeps a busy tab session busy and types nothing into any pane", func() {
		result := reloadResults()[tabBusy]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeBusy))
		gomega.Expect(result.ItemID).To(gomega.BeEmpty())
		gomega.Expect(result.Detail).To(gomega.Equal("status busy"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty(), "zero SendText calls: a busy tab is never typed into")
	})

	ginkgo.It("writes an idle headless session at once and queues nothing for it", func() {
		result := reloadResults()[headlessIdle]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeReloaded))
		gomega.Expect(result.ItemID).To(gomega.BeEmpty())
		gomega.Expect(idleIn.count()).To(gomega.Equal(1))
		gomega.Expect(idle.inboxSnapshot()).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a second run against the same pending item as queued, not as a new item", func() {
		first := reloadResults()[headlessBusy]
		second := reloadResults()[headlessBusy]

		gomega.Expect(second.Outcome).To(gomega.Equal(OutcomeQueued))
		gomega.Expect(second.ItemID).To(gomega.Equal(first.ItemID))
		gomega.Expect(second.Detail).To(gomega.ContainSubstring("already pending"))
	})

	ginkgo.It("keeps a busy session busy, with the error, when the inbox refuses it", func() {
		deps.Inbox = failingEnqueuer{err: stderrors.New("session exited")}

		result := reloadResults()[headlessBusy]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeBusy))
		gomega.Expect(result.ItemID).To(gomega.BeEmpty())
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("status busy"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("session exited"))
	})

	ginkgo.It("keeps every busy session busy when no inbox is wired", func() {
		deps.Inbox = nil

		result := reloadResults()[headlessBusy]

		gomega.Expect(result.Outcome).To(gomega.Equal(OutcomeBusy))
		gomega.Expect(f.child.inboxSnapshot()).To(gomega.BeEmpty())
	})

	ginkgo.It("queues the fleet command it was asked to deliver, per session", func() {
		report, err := RunFleetCommand(ctx, deps, "/mcp reconnect tts", nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			headlessBusy: FleetQueued,
			tabBusy:      FleetBusy,
			headlessIdle: FleetDelivered,
		}))
		items, err := f.sup.Inbox(ctx, headlessBusy)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(1))
		gomega.Expect(items[0].Text).To(gomega.Equal("/mcp reconnect tts"))
		for _, result := range report.Results {
			if result.SessionID == headlessBusy {
				gomega.Expect(result.ItemID).To(gomega.Equal(items[0].ID))
			}
		}
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
		gomega.Expect(idleIn.count()).To(gomega.Equal(1))
	})

	ginkgo.It("queues a session setting for a busy headless session and leaves a busy tab untouched", func() {
		report, err := RunFleetCommand(ctx, deps, "/effort high", []string{headlessBusy, tabBusy})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			headlessBusy: FleetQueued,
			tabBusy:      FleetBusy,
		}))
		items, err := f.sup.Inbox(ctx, headlessBusy)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(1))
		gomega.Expect(items[0].Text).To(gomega.Equal("/effort high"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty(), "zero SendText calls: a busy tab is never typed into")
		gomega.Expect(idleIn.count()).To(gomega.Equal(0), "the unnamed idle session is not written")
	})

	ginkgo.It("collapses a repeated session setting and keeps a different one apart", func() {
		itemID := func(command string) string {
			report, err := RunFleetCommand(ctx, deps, command, []string{headlessBusy})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(report.Results).To(gomega.HaveLen(1))
			gomega.Expect(report.Results[0].Outcome).To(gomega.Equal(FleetQueued))
			return report.Results[0].ItemID
		}

		first := itemID("/effort high")
		again := itemID("/effort high")
		other := itemID("/effort low")

		gomega.Expect(again).To(gomega.Equal(first))
		gomega.Expect(other).NotTo(gomega.Equal(first))
		items, err := f.sup.Inbox(ctx, headlessBusy)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(items).To(gomega.HaveLen(2))
	})

	// A typed nil would defeat the fleet path's own nil check and panic on the
	// first busy session of a daemon that has no supervisor.
	ginkgo.It("hands the fleet path a nil interface when the server has no supervisor", func() {
		gomega.Expect((&RosterToolServer{}).inboxEnqueuer() == nil).To(gomega.BeTrue())
	})
})
