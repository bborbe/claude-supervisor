// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("RosterToolServer.setGoal", func() {
	var (
		ctx        context.Context
		tabs       *fakeTabClient
		ledger     *fakeLedger
		supervisor *slashSupervisor
		locks      *SessionLocks
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		tabs = &fakeTabClient{}
		ledger = &fakeLedger{}
		locks = NewSessionLocks()
		supervisor = &slashSupervisor{
			toolSupervisor: &toolSupervisor{live: make(chan Event, 64)},
		}
	})

	newServer := func() *RosterToolServer {
		return &RosterToolServer{
			Supervisor: supervisor,
			Tabs:       tabs,
			Roster:     &fakeRoster{},
			Ledger:     ledger,
			Locks:      locks,
		}
	}

	run := func(server *RosterToolServer, agentID string, condition string) (string, error) {
		args, err := json.Marshal(map[string]string{"agent_id": agentID, "condition": condition})
		gomega.Expect(err).To(gomega.BeNil())
		return server.setGoal(ctx, args)
	}

	ginkgo.DescribeTable("refuses a condition it cannot arm, writing nothing",
		func(condition string, want string) {
			_, err := run(newServer(), "s1", condition)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring(want))
			// Nothing reaches either transport: a refused condition must never
			// become a turn the session has to read.
			gomega.Expect(supervisor.sent).To(gomega.BeEmpty())
			gomega.Expect(tabs.texts).To(gomega.BeEmpty())
		},
		ginkgo.Entry("empty", "", "condition is required"),
		ginkgo.Entry("whitespace only", "   \t ", "condition is required"),
		ginkgo.Entry("a newline", "done when tests pass\n/vault-cli:work-on-task x", "contains a line break"),
		ginkgo.Entry("a carriage return", "done when tests pass\r", "contains a line break"),
		ginkgo.Entry(
			"one character over the cap",
			strings.Repeat("a", MaxGoalConditionLength+1),
			"over the 4000-character cap",
		),
	)

	ginkgo.It("requires an agent id", func() {
		args, err := json.Marshal(map[string]string{"condition": "done"})
		gomega.Expect(err).To(gomega.BeNil())
		_, err = newServer().setGoal(ctx, args)
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("agent_id is required")))
	})

	ginkgo.It("arms a headless worker over its stdin", func() {
		response, err := run(newServer(), "s1", "done when make precommit exits 0")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(supervisor.sent).To(gomega.ConsistOf("/goal done when make precommit exits 0"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
		gomega.Expect(response).To(gomega.ContainSubstring(`"channel":"stdin"`))
		gomega.Expect(response).To(gomega.ContainSubstring(`"sent":true`))
	})

	ginkgo.It("trims the condition before arming it", func() {
		_, err := run(newServer(), "s1", "  done when tests pass  ")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(supervisor.sent).To(gomega.ConsistOf("/goal done when tests pass"))
	})

	ginkgo.It("arms a tab worker in its pane", func() {
		supervisor.getErr = ErrSessionNotFound
		ledger.rows = []LedgerRow{{SessionID: "s1", PaneID: "pane-1", Mode: "interactive"}}
		response, err := run(newServer(), "s1", "done when tests pass")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(tabs.texts).To(gomega.ConsistOf("/goal done when tests pass"))
		gomega.Expect(supervisor.sent).To(gomega.BeEmpty())
		gomega.Expect(response).To(gomega.ContainSubstring(`"channel":"pane"`))
		gomega.Expect(response).To(gomega.ContainSubstring(`"pane_id":"pane-1"`))
	})

	ginkgo.It("refuses an A2A or cluster worker by name", func() {
		supervisor.getErr = ErrSessionNotFound
		ledger.rows = []LedgerRow{{SessionID: "s1", Mode: "cluster"}}
		_, err := run(newServer(), "s1", "done when tests pass")
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("not a local tab or headless worker")))
		gomega.Expect(supervisor.sent).To(gomega.BeEmpty())
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a headless worker that is running a sequence, writing nothing", func() {
		release, ok := locks.TryAcquire("s1")
		gomega.Expect(ok).To(gomega.BeTrue())
		defer release()
		_, err := run(newServer(), "s1", "done when tests pass")
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("running a sequence")))
		gomega.Expect(supervisor.sent).To(gomega.BeEmpty())
	})
})
