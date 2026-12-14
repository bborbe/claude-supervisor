// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// goalSetterFake is a GoalSetter that returns a per-session error and records
// the condition each session was armed with.
type goalSetterFake struct {
	calls      map[string]int
	conditions map[string]string
	errByID    map[string]error
}

func (f *goalSetterFake) Run(_ context.Context, id string, condition string) error {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	if f.conditions == nil {
		f.conditions = map[string]string{}
	}
	f.calls[id]++
	f.conditions[id] = condition
	return f.errByID[id]
}

// goalInbox is an InboxEnqueuer that records the text per session and can refuse
// one id, so the busy-tab path (a session the supervisor does not hold) is
// reachable from a test.
type goalInbox struct {
	texts   map[string]string
	errByID map[string]error
}

func (f *goalInbox) Enqueue(
	_ context.Context,
	id string,
	request InboxRequest,
) (InboxItem, bool, error) {
	if err := f.errByID[id]; err != nil {
		return InboxItem{}, false, err
	}
	if f.texts == nil {
		f.texts = map[string]string{}
	}
	f.texts[id] = request.Text
	return InboxItem{ID: "item-" + id, State: AcceptedInboxItemState}, false, nil
}

func goalDeps(
	registry SessionRegistry,
	roster *reloadRoster,
	goals *goalSetterFake,
	inbox InboxEnqueuer,
) FleetGoalDeps {
	return FleetGoalDeps{
		Registry: registry,
		Roster:   roster,
		Goals:    goals,
		Inbox:    inbox,
	}
}

var _ = ginkgo.Describe("RunFleetGoal", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("arms every idle session with the shared condition", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
			status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
		}
		goals := &goalSetterFake{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Condition: "the tests pass"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetDelivered,
			"s2": FleetDelivered,
		}))
		gomega.Expect(goals.calls).To(gomega.Equal(map[string]int{"s1": 1, "s2": 1}))
		gomega.Expect(goals.conditions).To(gomega.Equal(map[string]string{
			"s1": "the tests pass",
			"s2": "the tests pass",
		}))
	})

	ginkgo.It("arms each named session with its own condition", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
			status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
		}
		goals := &goalSetterFake{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Sessions: map[string]string{"s1": "first", "s2": "second"}},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetDelivered,
			"s2": FleetDelivered,
		}))
		gomega.Expect(goals.conditions).To(gomega.Equal(map[string]string{
			"s1": "first",
			"s2": "second",
		}))
	})

	ginkgo.It("reports a map key that is not a live session as no-pane", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		goals := &goalSetterFake{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Sessions: map[string]string{"s1": "cond", "gone": "cond"}},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1":   FleetDelivered,
			"gone": FleetNoPane,
		}))
		gomega.Expect(goals.calls).To(gomega.Equal(map[string]int{"s1": 1}))
	})

	ginkgo.DescribeTable("refuses the shape once, delivering to nobody",
		func(request FleetGoalRequest) {
			registry := &reloadRegistry{
				entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
				status:  map[string]*string{"s1": statusPtr("idle")},
			}
			goals := &goalSetterFake{}
			report, err := RunFleetGoal(
				ctx, goalDeps(registry, &reloadRoster{}, goals, nil), request,
			)
			gomega.Expect(errors.Is(err, ErrFleetGoalShape)).To(gomega.BeTrue())
			gomega.Expect(report.Results).To(gomega.BeEmpty())
			gomega.Expect(goals.calls).To(gomega.BeEmpty())
		},
		ginkgo.Entry("both shapes", FleetGoalRequest{
			Condition: "shared",
			Sessions:  map[string]string{"s1": "own"},
		}),
		ginkgo.Entry("neither shape", FleetGoalRequest{}),
		ginkgo.Entry("a whitespace-only condition counts as absent", FleetGoalRequest{
			Condition: "   ",
		}),
	)

	ginkgo.It("refuses the whole run when one per-session condition is invalid", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{
				{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}, {PID: 12, SessionID: "s3"},
			},
			status: map[string]*string{
				"s1": statusPtr("idle"), "s2": statusPtr("idle"), "s3": statusPtr("idle"),
			},
		}
		goals := &goalSetterFake{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Sessions: map[string]string{
				"s1": "fine", "s2": "two\nlines", "s3": "fine",
			}},
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("condition for session s2 is invalid"))
		gomega.Expect(report.Results).To(gomega.BeEmpty())
		gomega.Expect(goals.calls).To(gomega.BeEmpty(), "nothing may be delivered after a refusal")
	})

	ginkgo.It("queues the goal in a busy headless child's inbox", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("busy")},
		}
		inbox := &goalInbox{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, &goalSetterFake{}, inbox),
			FleetGoalRequest{Condition: "the tests pass"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetQueued,
		}))
		gomega.Expect(report.Results[0].ItemID).To(gomega.Equal("item-s1"))
		gomega.Expect(inbox.texts).To(gomega.Equal(map[string]string{
			"s1": "/goal the tests pass",
		}))
	})

	ginkgo.It("skips a busy tab as busy, typing nothing into it", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("busy")},
		}
		inbox := &goalInbox{errByID: map[string]error{"s1": ErrSessionNotFound}}
		goals := &goalSetterFake{}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, inbox),
			FleetGoalRequest{Condition: "the tests pass"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetBusy,
		}))
		gomega.Expect(goals.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("reports no-pane for a shell", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("shell")},
		}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, &goalSetterFake{}, nil),
			FleetGoalRequest{Condition: "cond"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetNoPane,
		}))
	})

	ginkgo.It("reports failed when a session's status cannot be read", func() {
		registry := &fleetStatusRegistry{
			reloadRegistry: reloadRegistry{
				entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
				status:  map[string]*string{"s1": statusPtr("idle")},
			},
			statusErr: map[string]error{"s1": errors.New("registry unreadable")},
		}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, &goalSetterFake{}, nil),
			FleetGoalRequest{Condition: "cond"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetFailed,
		}))
	})

	ginkgo.It("reports refused when the composer never became ready", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		goals := &goalSetterFake{errByID: map[string]error{
			"s1": errors.New("pane 7 showed no empty composer within 8s, so nothing was typed"),
		}}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Condition: "cond"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetRefused,
		}))
	})

	ginkgo.It("reports no-pane when no transport reaches the session", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		goals := &goalSetterFake{errByID: map[string]error{
			"s1": errors.New("agent s1 is a interactive worker with no pane and no live child"),
		}}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, &reloadRoster{}, goals, nil),
			FleetGoalRequest{Condition: "cond"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetNoPane,
		}))
	})

	ginkgo.It("reports the population diff against the roster", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		roster := &reloadRoster{rows: []AgentRow{
			{AgentID: "s1", SessionID: "s1"},
			{AgentID: "s2", SessionID: "s2"},
		}}
		report, err := RunFleetGoal(
			ctx, goalDeps(registry, roster, &goalSetterFake{}, nil),
			FleetGoalRequest{Condition: "cond"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(report.Extra).To(gomega.Equal([]string{"s2"}))
		gomega.Expect(report.Missing).To(gomega.BeEmpty())
	})
})
