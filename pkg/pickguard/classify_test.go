// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pickguard

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Synthetic card texts — not drawn from the 666-card SC1 window — so a
// memorised allowlist fails these tests.
var _ = Describe("Classify — stopped two-way classes", func() {
	It("stops start-session", func() {
		d := Decide("Start a headless session on the recommended task \"Tidy the report generator\"?", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
		Expect(d.Door).To(Equal(DoorTwoWay))
		Expect(d.Reason).To(ContainSubstring("decide it yourself"))
	})

	It("stops raise-task", func() {
		d := Decide("Raise \"Wire the nightly export into the reporting job\"? Its readiness audit scored 8/10.", "")
		Expect(d.Class).To(Equal(ClassRaiseTask))
		Expect(d.Allow).To(BeFalse())
	})

	It("stops close-defer-retire", func() {
		d := Decide("Retire the stale task \"Prune the old dashboard\"?", "")
		Expect(d.Class).To(Equal(ClassCloseDeferRetire))
		Expect(d.Allow).To(BeFalse())
	})

	It("stops apply-page-edits", func() {
		d := Decide("Apply the /unblock proposals to the goal page? Two suffixes and one label.", "")
		Expect(d.Class).To(Equal(ClassApplyPageEdits))
		Expect(d.Allow).To(BeFalse())
	})

	It("stops process-next-step", func() {
		d := Decide("What should the goal loop do for the rest of the evening?", "")
		Expect(d.Class).To(Equal(ClassProcessNextStep))
		Expect(d.Allow).To(BeFalse())
	})

	It("stops recheck-poll", func() {
		d := Decide("Re-check at 14:30 whether the backup job has finished?", "")
		Expect(d.Class).To(Equal(ClassRecheckPoll))
		Expect(d.Allow).To(BeFalse())
	})

	It("strips a pick — prefix before matching", func() {
		d := Decide("pick — 1. Start the headless worker now (recommended) · 2. leave it", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
	})
})

var _ = Describe("Classify — protected kinds pass", func() {
	It("passes a one-way production deploy", func() {
		d := Decide("Deploy the candle handlers v0.4.0 to prod (bborbe/nuke#2128)?", "")
		Expect(d.Allow).To(BeTrue())
		Expect(d.Door).To(Equal(DoorProtected))
	})

	It("passes a one-way install / restart", func() {
		d := Decide("Install the telemetry sidecar v0.12.0 on this Mac (installed cask 0.11.0).", "")
		Expect(d.Class).To(Equal(ClassInstallRestart))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a credential rotation", func() {
		d := Decide("Rotate the Discord Bot Token and write the new value into TeamVault.", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a live-trading / TDR action", func() {
		d := Decide("Approve the TDR for the live account strategy change?", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a criterion wording change", func() {
		d := Decide("Reword SC2 of the task so the probe counts a stalled run?", "")
		Expect(d.Class).To(Equal(ClassCriteriaWording))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a criterion confirmation", func() {
		d := Decide("Confirm the changed closing items of the goal?", "criteria-confirm:abc")
		Expect(d.Class).To(Equal(ClassCriteriaConfirm))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a content and taste verdict (play-test go-live)", func() {
		d := Decide("Echo Sky Run, level 4-2 as a plain room: is the level good enough to go live?", "")
		Expect(d.Class).To(Equal(ClassContentTaste))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes an operator-reserved task approval", func() {
		d := Decide("Approve the task \"Publish the release notes\"?", "")
		Expect(d.Class).To(Equal(ClassApproveTask))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a command approval closer", func() {
		d := Decide("approve: `vault-cli task approve \"Do the thing\" --vault private-personal`", "")
		Expect(d.Class).To(Equal(ClassApproveCommand))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a review closer (uncertain)", func() {
		d := Decide("review: the install card on the board — reply `run it`", "")
		Expect(d.Class).To(Equal(ClassReviewCloser))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a scope decision", func() {
		d := Decide("Scope decision for \"Run the fleet manager in dev\": the readiness audit returned UNFIXABLE.", "")
		Expect(d.Class).To(Equal(ClassScopeDecision))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a floor acceptance", func() {
		d := Decide("Accept the practical floor for SC3 of the CPU task?", "")
		Expect(d.Class).To(Equal(ClassFloorAcceptance))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes an operator physical action", func() {
		d := Decide("Regenerate the GitHub PAT for the homebrew tap — browser-only step.", "")
		Expect(d.Class).To(Equal(ClassOperatorAction))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes a permission prompt card", func() {
		d := Decide("pick — 1. allow the worker's read-only probe · 2. deny", "")
		Expect(d.Class).To(Equal(ClassPermissionAllow))
		Expect(d.Allow).To(BeTrue())
	})

	It("passes an uncertain card", func() {
		d := Decide("Which wording should the intake note carry?", "")
		Expect(d.Allow).To(BeTrue())
		Expect(d.Door).To(Equal(DoorProtected))
	})
})

var _ = Describe("Classify — precedence and pick options", func() {
	It("does not let a content-taste word swallow a start-session card", func() {
		d := Decide("Start a headless session to repair the failing test?", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
	})

	It("does not let a content-taste word swallow a raise-task card", func() {
		d := Decide("Raise \"Ship the nightly export\"?", "")
		Expect(d.Class).To(Equal(ClassRaiseTask))
		Expect(d.Allow).To(BeFalse())
	})

	It("does not read a card that only names Echo Sky Run as content-taste", func() {
		d := Decide("Which tasks should I create and start for the new Echo Sky Run chapter?", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
	})

	It("keeps a content question about Echo Sky Run as content-taste", func() {
		d := Decide("Echo Sky Run: shall I start the second round of artwork fixes from the play-test notes?", "")
		Expect(d.Class).To(Equal(ClassContentTaste))
		Expect(d.Allow).To(BeTrue())
	})

	It("does not match 'the oxygen' as the ox", func() {
		d := Decide("Is the oxygen level in the tank normal?", "")
		Expect(d.Class).NotTo(Equal(ClassContentTaste))
	})

	It("stops a two-way option that is not option 1", func() {
		d := Decide("pick — 1. leave it · 2. Raise \"Wire the nightly export\"?", "")
		Expect(d.Class).To(Equal(ClassRaiseTask))
		Expect(d.Allow).To(BeFalse())
	})

	It("lets the card through when a pick menu offers a protected option (two-way first)", func() {
		d := Decide("pick — 1. start the task · 2. deploy to production", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("lets the card through when a pick menu offers a protected option (protected first)", func() {
		d := Decide("pick — 1. deploy to production · 2. start the task", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("lets the card through when an option stays uncertain beside a two-way one", func() {
		d := Decide("pick — 1. start the task · 2. ask the vendor", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("lets a protected question text through even when every option is two-way", func() {
		d := Decide("pick — Change the wording of SC2? 1. start the task · 2. raise a task", "")
		Expect(d.Class).To(Equal(ClassCriteriaWording))
		Expect(d.Allow).To(BeTrue())
	})

	It("ignores a generic option beside a two-way one", func() {
		d := Decide("pick — 1. start the task · 2. not now", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
	})
})

var _ = Describe("Classify — general two-way rules", func() {
	It("stops an apply-the-page-fixes question", func() {
		d := Decide("Apply the page fixes to the goal page now?", "")
		Expect(d.Class).To(Equal(ClassApplyPageEdits))
		Expect(d.Allow).To(BeFalse())
	})

	It("passes a similar protected card about the page fixes", func() {
		d := Decide("Approve the task that applies the page fixes?", "")
		Expect(d.Allow).To(BeTrue())
	})

	It("stops a session parked on a wait that has ended", func() {
		d := Decide("Session 1234 is parked on a wait that has ended.", "")
		Expect(d.Class).To(Equal(ClassCloseDeferRetire))
		Expect(d.Allow).To(BeFalse())
	})

	It("passes a similar protected card about a wait", func() {
		d := Decide("Reword SC3 so a wait that has ended counts as done?", "")
		Expect(d.Class).To(Equal(ClassCriteriaWording))
		Expect(d.Allow).To(BeTrue())
	})

	It("stops a refused restart of a topic manager", func() {
		d := Decide("The restart of the topic manager was refused again — which way forward?", "")
		Expect(d.Class).To(Equal(ClassStartSession))
		Expect(d.Allow).To(BeFalse())
	})

	It("passes a similar protected card about a restart", func() {
		d := Decide("Approve the task that restarts the topic manager?", "")
		Expect(d.Allow).To(BeTrue())
	})
})
