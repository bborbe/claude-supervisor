// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// censusNow is the literal clock every spec in this package pins. No spec reads
// the wall clock.
var censusNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local)

// Shorthand rows for the reduction table.
var (
	runnable   = managerfleet.TaskFacts{Name: "Runnable", Key: "ready", Class: managerfleet.ClassRunnable}
	review     = managerfleet.TaskFacts{Name: "Review", Key: "waiting", Class: managerfleet.ClassOperator}
	approval   = managerfleet.TaskFacts{Name: "Approval", Key: "approval", Class: managerfleet.ClassOperator}
	external   = managerfleet.TaskFacts{Name: "Deferred", Key: "ready", Class: managerfleet.ClassExternal}
	terminal   = managerfleet.TaskFacts{Name: "Done", Key: "done", Class: managerfleet.ClassTerminal}
	liveDone   = managerfleet.TaskFacts{Name: "Lingering", Key: "done", Class: managerfleet.ClassTerminal, Live: true}
	liveWorker = managerfleet.TaskFacts{Name: "Busy", Key: "progressing", Class: managerfleet.ClassRunnable, Live: true}
)

var _ = Describe("BucketFor", func() {
	DescribeTable("applies the rules in order, first match wins",
		func(in managerfleet.Input, bucket managerfleet.Bucket, reason string) {
			verdict := managerfleet.BucketFor(in)

			Expect(verdict.Bucket).To(Equal(bucket))
			Expect(verdict.Reason).To(Equal(reason))
		},
		// Rule 1: an unreadable input outranks everything, a completed page included —
		// every later rule would be answering from a guess.
		Entry("UNRESOLVED when an input could not be read",
			managerfleet.Input{
				Kind: "goal", Unreadable: "tasks of vault v could not be read",
				SubjectStatus: "completed", Stopped: true,
				Tasks: []managerfleet.TaskFacts{runnable},
			},
			managerfleet.BucketUnresolved, "tasks of vault v could not be read"),
		// Rule 2: the page's own status, over a stand-down and over runnable work.
		Entry("READY-CLOSE when the subject page is completed",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "completed", Stopped: true,
				Tasks: []managerfleet.TaskFacts{runnable, liveWorker},
			},
			managerfleet.BucketReadyClose, "goal page is completed"),
		Entry("READY-CLOSE when the subject page is aborted",
			managerfleet.Input{Kind: "topic", SubjectStatus: "aborted"},
			managerfleet.BucketReadyClose, "topic page is aborted"),
		// Rule 3: a deliberate stop over runnable work, even with a worker still live.
		Entry("WAIT-OPERATOR when stood down over runnable work",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress", Stopped: true,
				Tasks: []managerfleet.TaskFacts{runnable, liveWorker, review},
			},
			managerfleet.BucketWaitOperator, "stood down with 2 runnable tasks — only you release it"),
		// Rule 4, first arm: a runnable task.
		Entry("WORKING when a task is runnable",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: []managerfleet.TaskFacts{runnable, runnable, review, external, terminal},
			},
			managerfleet.BucketWorking, "2 runnable tasks"),
		// Rule 4, second arm: a live worker with zero runnable tasks.
		Entry("WORKING when a worker is live and nothing is runnable",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: []managerfleet.TaskFacts{liveDone, review, external},
			},
			managerfleet.BucketWorking, "1 live worker"),
		Entry("WORKING names both the workers and the tasks",
			managerfleet.Input{
				Kind:  "goal",
				Tasks: []managerfleet.TaskFacts{liveWorker, runnable},
			},
			managerfleet.BucketWorking, "1 live worker, 2 runnable tasks"),
		// Rule 5: nothing runnable, something in the operator's hands.
		Entry("WAIT-OPERATOR when the only open ask is a review",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: []managerfleet.TaskFacts{review, external, terminal},
			},
			managerfleet.BucketWaitOperator, "waits on your review: Review"),
		Entry("WAIT-OPERATOR when the only open ask is an approval",
			managerfleet.Input{Kind: "goal", Tasks: []managerfleet.TaskFacts{approval}},
			managerfleet.BucketWaitOperator, "waits on your approval: Approval"),
		Entry("WAIT-OPERATOR names the first of several asks",
			managerfleet.Input{Kind: "goal", Tasks: []managerfleet.TaskFacts{approval, review}},
			managerfleet.BucketWaitOperator, "2 tasks wait on you, first: Approval"),
		// Rule 6: nothing runnable and nothing for the operator.
		Entry("WAIT-EXTERNAL when every open task waits on something outside",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: []managerfleet.TaskFacts{external, external, external, terminal},
			},
			managerfleet.BucketWaitExternal, "all 3 open tasks are deferred, blocked or held"),
		Entry("WAIT-EXTERNAL with a single open task",
			managerfleet.Input{Kind: "goal", Tasks: []managerfleet.TaskFacts{external}},
			managerfleet.BucketWaitExternal, "the only open task is deferred, blocked or held"),
		Entry("WAIT-EXTERNAL when every task is done and the page is not",
			managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: []managerfleet.TaskFacts{terminal, terminal},
			},
			managerfleet.BucketWaitExternal, "no open task: all 2 are done and the goal page is not"),
		Entry("WAIT-EXTERNAL when nothing is tracked",
			managerfleet.Input{Kind: "topic", SubjectStatus: "in_progress"},
			managerfleet.BucketWaitExternal, "no tracked tasks"),
	)

	// The stand-down rule needs BOTH halves. A marker over nothing runnable is not
	// a deliberate stop of work: the row falls through to what its tasks say.
	It("does not read a stand-down with nothing runnable as the deliberate-stop row", func() {
		waiting := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal", Stopped: true,
			Tasks: []managerfleet.TaskFacts{external, terminal},
		})
		Expect(waiting.Bucket).To(Equal(managerfleet.BucketWaitExternal))

		asked := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal", Stopped: true,
			Tasks: []managerfleet.TaskFacts{review, external},
		})
		Expect(asked.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(asked.Reason).To(Equal("waits on your review: Review"))
	})

	It("counts every class, every live worker and every parked worker", func() {
		parkedReview := review
		parkedReview.Parked = true
		parkedDone := terminal
		parkedDone.Parked = true

		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal",
			Tasks: []managerfleet.TaskFacts{
				runnable, liveWorker, review, approval, external, terminal, liveDone,
				parkedReview, parkedDone,
			},
		})

		Expect(verdict.Counts).To(Equal(managerfleet.Counts{
			Runnable: 2, Operator: 3, External: 1, Terminal: 3, LiveWorkers: 2, ParkedWorkers: 2,
		}))
	})

	// A parked worker is a fact the row reports, never a rule: the same input with
	// and without the parked session lands in the same bucket for the same reason.
	// Only a LIVE worker reaches rule 4.
	DescribeTable("does not let a parked worker change the bucket",
		func(task managerfleet.TaskFacts, bucket managerfleet.Bucket) {
			parked := task
			parked.Parked = true
			rest := []managerfleet.TaskFacts{external, terminal}

			without := managerfleet.BucketFor(managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: append([]managerfleet.TaskFacts{task}, rest...),
			})
			with := managerfleet.BucketFor(managerfleet.Input{
				Kind: "goal", SubjectStatus: "in_progress",
				Tasks: append([]managerfleet.TaskFacts{parked}, rest...),
			})

			Expect(without.Bucket).To(Equal(bucket))
			Expect(with.Bucket).To(Equal(without.Bucket))
			Expect(with.Reason).To(Equal(without.Reason))
			Expect(without.Counts.ParkedWorkers).To(Equal(0))
			Expect(with.Counts.ParkedWorkers).To(Equal(1))
			Expect(with.Counts.LiveWorkers).To(Equal(0))
		},
		Entry("on a task waiting on something outside", external, managerfleet.BucketWaitExternal),
		Entry("on a finished task", terminal, managerfleet.BucketWaitExternal),
		Entry("on a task in the operator's hands", review, managerfleet.BucketWaitOperator),
		Entry("on a runnable task", runnable, managerfleet.BucketWorking),
	)

	// The census fails toward WORKING: a row of a class this package does not know
	// must never help a manager out of WORKING.
	It("counts a task of an unknown class as runnable", func() {
		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind:  "goal",
			Tasks: []managerfleet.TaskFacts{{Name: "Odd", Class: managerfleet.Class("unheard-of")}},
		})

		Expect(verdict.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(verdict.Counts.Runnable).To(Equal(1))
	})
})

// keyTable is the documented key → class mapping, restated here so that a change
// to either side is a failing spec rather than a silent drift.
var keyTable = map[string]managerfleet.Class{
	"progressing":  managerfleet.ClassRunnable,
	"ready":        managerfleet.ClassRunnable,
	"problem":      managerfleet.ClassRunnable,
	"orphaned":     managerfleet.ClassRunnable,
	"unregistered": managerfleet.ClassRunnable,
	"other":        managerfleet.ClassRunnable,
	"waiting":      managerfleet.ClassOperator,
	"approval":     managerfleet.ClassOperator,
	"yours":        managerfleet.ClassOperator,
	"external":     managerfleet.ClassExternal,
	"declared":     managerfleet.ClassExternal,
	"hold":         managerfleet.ClassExternal,
	"backlog":      managerfleet.ClassExternal,
	"upstream":     managerfleet.ClassExternal,
	"done":         managerfleet.ClassTerminal,
}

var _ = Describe("ClassOfKey", func() {
	// A key added to the sweep gate must be placed here deliberately. This spec
	// fails the day sweepgate.BucketOrder grows a key the table does not name.
	It("places every bucket key the sweep gate can return", func() {
		for _, key := range sweepgate.BucketOrder {
			Expect(keyTable).To(HaveKey(key), "sweepgate key %q has no documented class", key)
			Expect(managerfleet.ClassOfKey(key)).To(Equal(keyTable[key]), "key %q", key)
		}
		Expect(keyTable).To(HaveLen(len(sweepgate.BucketOrder)))
	})

	It("maps a key it does not know to runnable, so the manager reads WORKING", func() {
		class := managerfleet.ClassOfKey("a-key-added-later")
		Expect(class).To(Equal(managerfleet.ClassRunnable))

		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind:  "goal",
			Tasks: []managerfleet.TaskFacts{{Name: "New", Key: "a-key-added-later", Class: class}},
		})
		Expect(verdict.Bucket).To(Equal(managerfleet.BucketWorking))
	})

	// The contract page carries the same table. Each key must appear there on a row
	// naming the class the code returns.
	It("matches the mapping table in docs/manager-census.md", func() {
		raw, err := os.ReadFile("../../docs/manager-census.md")
		Expect(err).To(BeNil())
		for _, key := range sweepgate.BucketOrder {
			row := "| `" + key + "` | " + string(managerfleet.ClassOfKey(key)) + " |"
			Expect(string(raw)).To(ContainSubstring(row), "docs row for key %q", key)
		}
	})
})

var _ = Describe("FactsOf", func() {
	noHolds := map[string]sweepgate.Hold{}

	facts := func(task sweepgate.Task) managerfleet.TaskFacts {
		return managerfleet.FactsOf(censusNow, noHolds, task)
	}

	// The blocker rule is the sweep gate's: a blocker that is already completed
	// no longer blocks, so the row is ready and the manager has work.
	It("counts a task whose blocker is completed as runnable", func() {
		tasks := []sweepgate.Task{
			{Name: "After", Status: "next", Phase: "planning", BlockedBy: []string{"Before"}},
		}
		sweepgate.ApplyBlockedUpstream(tasks, map[string]string{"Before": "completed"})

		after := facts(tasks[0])

		Expect(after.Key).To(Equal("ready"))
		Expect(after.Class).To(Equal(managerfleet.ClassRunnable))
		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal", Tasks: []managerfleet.TaskFacts{after},
		})
		Expect(verdict.Bucket).To(Equal(managerfleet.BucketWorking))
	})

	It("counts a task whose blocker is still open as external", func() {
		tasks := []sweepgate.Task{
			{Name: "After", Status: "next", Phase: "planning", BlockedBy: []string{"Before"}},
		}
		sweepgate.ApplyBlockedUpstream(tasks, map[string]string{"Before": "in_progress"})

		after := facts(tasks[0])

		Expect(after.Key).To(Equal("upstream"))
		Expect(after.Class).To(Equal(managerfleet.ClassExternal))
		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal", Tasks: []managerfleet.TaskFacts{after},
		})
		Expect(verdict.Bucket).To(Equal(managerfleet.BucketWaitExternal))
	})

	It("yields WORKING for a row the sweep gate itself cannot place", func() {
		odd := facts(sweepgate.Task{Name: "Odd", Status: "weird", Phase: "unknown"})

		Expect(odd.Key).To(Equal("other"))
		Expect(odd.Class).To(Equal(managerfleet.ClassRunnable))
		verdict := managerfleet.BucketFor(managerfleet.Input{
			Kind: "goal", Tasks: []managerfleet.TaskFacts{odd},
		})
		Expect(verdict.Bucket).To(Equal(managerfleet.BucketWorking))
	})

	DescribeTable("folds the sweep gate's row into a class",
		func(task sweepgate.Task, key string, class managerfleet.Class) {
			got := facts(task)

			Expect(got.Key).To(Equal(key))
			Expect(got.Class).To(Equal(class))
		},
		Entry("a completed task is terminal",
			sweepgate.Task{Status: "completed"}, "done", managerfleet.ClassTerminal),
		Entry("an aborted task is terminal",
			sweepgate.Task{Status: "aborted"}, "done", managerfleet.ClassTerminal),
		Entry("a held status is external",
			sweepgate.Task{Status: "hold"}, "hold", managerfleet.ClassExternal),
		Entry("a backlog task is external",
			sweepgate.Task{Status: "backlog"}, "backlog", managerfleet.ClassExternal),
		Entry("a raised review is the operator's",
			sweepgate.Task{Status: "in_progress", Phase: "human_review"},
			"waiting", managerfleet.ClassOperator),
		// A parked worker's gate may be its manager's to answer: the manager has work.
		Entry("a parked worker is runnable, not the operator's",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Liveness: sweepgate.LivenessParked},
			"waiting", managerfleet.ClassRunnable),
		Entry("an unapproved task is the operator's",
			sweepgate.Task{Status: "in_progress", Phase: "todo"},
			"approval", managerfleet.ClassOperator),
		Entry("a machine-watched wait is external",
			sweepgate.Task{Status: "in_progress", Phase: "execution", ExternalWait: true},
			"external", managerfleet.ClassExternal),
		Entry("a declared wait is external",
			sweepgate.Task{Status: "in_progress", Phase: "execution", DeclaredWaitActive: true},
			"declared", managerfleet.ClassExternal),
		Entry("a human's own task is the operator's",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Role: "human"},
			"yours", managerfleet.ClassOperator),
		// `role: manager` is a manager's own work, not the operator's.
		Entry("a manager's own task is runnable",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Role: "manager"},
			"yours", managerfleet.ClassRunnable),
		Entry("a stalled task is runnable",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Stuck: true},
			"problem", managerfleet.ClassRunnable),
		Entry("a live worker on an unregistered gate is runnable",
			sweepgate.Task{Status: "in_progress", Phase: "execution", UnregisteredPark: true},
			"unregistered", managerfleet.ClassRunnable),
		Entry("an approved task not yet started is runnable",
			sweepgate.Task{Status: "next", Phase: "planning"},
			"ready", managerfleet.ClassRunnable),
		Entry("a task in execution is runnable",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Session: "session-a"},
			"progressing", managerfleet.ClassRunnable),
		Entry("an empty-id task in execution is an offer",
			sweepgate.Task{Status: "in_progress", Phase: "execution"},
			"ready", managerfleet.ClassRunnable),
		// The deferred overlay, wherever the sweep gate renders it.
		Entry("a deferred ready task is external",
			sweepgate.Task{Status: "next", Phase: "planning", DeferDate: "2099-01-01"},
			"ready", managerfleet.ClassExternal),
		Entry("a deferred task in execution is external",
			sweepgate.Task{Status: "in_progress", Phase: "execution", Session: "session-a", DeferDate: "2099-01-01"},
			"progressing", managerfleet.ClassExternal),
		Entry("a deferred empty-id task in execution is external",
			sweepgate.Task{Status: "in_progress", Phase: "execution", DeferDate: "2099-01-01"},
			"ready", managerfleet.ClassExternal),
		Entry("a deferred unapproved task is external",
			sweepgate.Task{Status: "in_progress", Phase: "todo", DeferDate: "2099-01-01"},
			"approval", managerfleet.ClassExternal),
		Entry("a defer date in the past defers nothing",
			sweepgate.Task{Status: "next", Phase: "planning", DeferDate: "2020-01-01"},
			"ready", managerfleet.ClassRunnable),
		// A raised gate is never hidden by a defer date.
		Entry("a deferred review is still the operator's",
			sweepgate.Task{Status: "in_progress", Phase: "human_review", DeferDate: "2099-01-01"},
			"waiting", managerfleet.ClassOperator),
	)

	It("reads a held session as external, and a held done row as terminal", func() {
		holds := map[string]sweepgate.Hold{"held": {Reason: "operator parked it"}}

		open := managerfleet.FactsOf(censusNow, holds,
			sweepgate.Task{Status: "in_progress", Phase: "execution", Session: "held"})
		done := managerfleet.FactsOf(censusNow, holds,
			sweepgate.Task{Status: "completed", Session: "held"})

		Expect(open.Class).To(Equal(managerfleet.ClassExternal))
		Expect(done.Class).To(Equal(managerfleet.ClassTerminal))
	})

	It("reports a live session as a live worker whatever the row's class", func() {
		busy := facts(sweepgate.Task{
			Status: "in_progress", Phase: "execution", Liveness: sweepgate.LivenessLive,
		})
		lingering := facts(sweepgate.Task{Status: "completed", Liveness: sweepgate.LivenessLive})
		parked := facts(sweepgate.Task{
			Status: "in_progress", Phase: "execution", Liveness: sweepgate.LivenessParked,
		})

		Expect(busy.Live).To(BeTrue())
		Expect(lingering.Live).To(BeTrue())
		Expect(parked.Live).To(BeFalse())
	})

	It("reports a parked session as a parked worker whatever the row's class", func() {
		parked := facts(sweepgate.Task{
			Status: "in_progress", Phase: "execution", Liveness: sweepgate.LivenessParked,
		})
		parkedReview := facts(sweepgate.Task{
			Status: "in_progress", Phase: "human_review", Liveness: sweepgate.LivenessParked,
		})
		parkedDone := facts(sweepgate.Task{Status: "completed", Liveness: sweepgate.LivenessParked})
		busy := facts(sweepgate.Task{
			Status: "in_progress", Phase: "execution", Liveness: sweepgate.LivenessLive,
		})
		unowned := facts(sweepgate.Task{Status: "in_progress", Phase: "execution"})

		Expect(parked.Parked).To(BeTrue())
		Expect(parked.Class).To(Equal(managerfleet.ClassRunnable))
		Expect(parkedReview.Parked).To(BeTrue())
		Expect(parkedReview.Class).To(Equal(managerfleet.ClassOperator))
		Expect(parkedDone.Parked).To(BeTrue())
		Expect(parkedDone.Class).To(Equal(managerfleet.ClassTerminal))
		// Live and parked never overlap, and a row with no session is neither.
		Expect(busy.Parked).To(BeFalse())
		Expect(unowned.Parked).To(BeFalse())
		Expect(unowned.Live).To(BeFalse())
	})
})
