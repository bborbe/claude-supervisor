// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// answerTierEnforceScript is the probe path the fixtures wire. It matches no real
// file: the runner is a fake.
const answerTierEnforceScript = "/scripts/answer-tier.py"

// answerTierEnforceBody is a question-kind answer the path accepts on its own
// terms, so a refusal can only come from the tier enforcement.
const answerTierEnforceBody = `{"agent_id":"w1","request_id":"r1","behavior":"allow","answers":{"Pick one":"alpha"}}`

var _ = ginkgo.Describe("answer_permission tier enforcement", func() {
	var (
		ctx        context.Context
		scripts    *fakeScriptRunner
		supervisor *toolSupervisor
		server     *RosterToolServer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		scripts = &fakeScriptRunner{results: map[string]ScriptResult{}}
		supervisor = &toolSupervisor{
			live:     make(chan Event, 64),
			question: &Question{RequestID: "r1", Kind: AnswerKindQuestion},
		}
		server = &RosterToolServer{
			Supervisor: supervisor,
			Scripts:    scripts,
			AnswerTier: scriptedAnswerTier{scripts: scripts},
		}
	})

	ginkgo.It("refuses a caller that is not the expected tier, before settling", func() {
		scripts.results[answerTierEnforceScript] = ScriptResult{
			ExitCode: 1,
			Stdout: `{"allowed":false,"expected":"mgr-1","tier":"goal",` +
				`"answerer":"spawner","reason":"the goal manager owns it"}`,
		}
		_, err := server.answerPermission(
			ctx, json.RawMessage(answerTierEnforceBody), "spawner",
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("expected tier"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("mgr-1"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("allows the expected tier to settle the park", func() {
		scripts.results[answerTierEnforceScript] = ScriptResult{
			ExitCode: 0,
			Stdout: `{"allowed":true,"expected":"mgr-1","tier":"goal",` +
				`"answerer":"mgr-1","reason":"the goal manager owns it"}`,
		}
		_, err := server.answerPermission(
			ctx, json.RawMessage(answerTierEnforceBody), "mgr-1",
		)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("returns answer_tier on a successful answer", func() {
		scripts.results[answerTierEnforceScript] = ScriptResult{
			ExitCode: 0,
			Stdout: `{"allowed":true,"expected":"mgr-1","tier":"goal",` +
				`"answerer":"mgr-1","reason":"the goal manager owns it"}`,
		}
		reply, err := server.answerPermission(
			ctx, json.RawMessage(answerTierEnforceBody), "mgr-1",
		)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(reply).To(gomega.ContainSubstring("answer_tier"))
		gomega.Expect(reply).To(gomega.ContainSubstring("mgr-1"))
	})

	ginkgo.It("refuses a non-tier caller on a permission park too", func() {
		supervisor.question = &Question{
			RequestID: "r1",
			Kind:      AnswerKindPermission,
			ToolName:  "Bash",
			Input:     map[string]any{"command": "ls"},
		}
		server.PermissionTierEntries = nil
		scripts.results[answerTierEnforceScript] = ScriptResult{
			ExitCode: 1,
			Stdout: `{"allowed":false,"expected":"mgr-1","tier":"goal",` +
				`"answerer":"spawner","reason":"the goal manager owns it"}`,
		}
		_, err := server.answerPermission(
			ctx, json.RawMessage(`{"agent_id":"w1","request_id":"r1","behavior":"allow"}`),
			"spawner",
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("expected tier"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})
})

// scriptedAnswerTier reads the fixture ScriptResult for the probe path and
// decodes its JSON as the in-process resolver's verdict.
type scriptedAnswerTier struct {
	scripts *fakeScriptRunner
}

func (s scriptedAnswerTier) Resolve(_ context.Context, _, _ string) (AnswerTier, string) {
	result := s.scripts.results[answerTierEnforceScript]
	var out AnswerTier
	if err := json.Unmarshal([]byte(result.Stdout), &out); err != nil {
		return AnswerTier{}, "the answer-tier probe returned unparseable output"
	}
	return out, ""
}

// cardBoardStore is a race-free BoardStore for the answer-path specs: the
// settled-card close runs in a goroutine, so every field is mutex-guarded.
type cardBoardStore struct {
	mutex     sync.Mutex
	items     []BoardItem
	openErr   error
	openCalls int
	answers   []string
}

func (s *cardBoardStore) Open(context.Context) ([]BoardItem, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.openCalls++
	if s.openErr != nil {
		return nil, s.openErr
	}
	return s.items, nil
}

func (s *cardBoardStore) Get(_ context.Context, itemID string) (BoardItem, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, item := range s.items {
		if item.ItemID == itemID {
			return item, nil
		}
	}
	return BoardItem{}, fmt.Errorf("no such item %s", itemID)
}

func (s *cardBoardStore) RecordAttempt(
	context.Context, string, string, string, string, string,
) error {
	return nil
}

func (s *cardBoardStore) Answer(
	_ context.Context, itemID, answeredBy, _, decision, _, _ string,
) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.answers = append(s.answers, itemID+"="+answeredBy+":"+decision)
	return nil
}

// fakeCallerResolver serves the answer path's local manager-state read from a
// map, so a spec drives the cannot-tell acceptance and the escalated-target
// match without a manager registration directory or a session registry.
type fakeCallerResolver struct {
	callers  map[string]AnswerCaller
	failures map[string]string
}

func (f fakeCallerResolver) Resolve(_ context.Context, callerID string) (AnswerCaller, string) {
	if reason, ok := f.failures[callerID]; ok {
		return AnswerCaller{}, reason
	}
	if caller, ok := f.callers[callerID]; ok {
		return caller, ""
	}
	return AnswerCaller{}, "no manager registration for " + callerID
}

// liveManager is a caller with a goal, topic or fleet manager registration.
func liveManager(branch, subject string) AnswerCaller {
	return AnswerCaller{Registered: true, Branch: branch, Subject: subject, Live: true}
}

// permissionParkQuestion is a manager-tier permission park on worker session s1
// (the id toolSupervisor.Get reports).
func permissionParkQuestion() *Question {
	return &Question{
		RequestID: "r1",
		Kind:      AnswerKindPermission,
		ToolName:  "Bash",
		Input:     map[string]any{"command": "ls"},
	}
}

// permissionAnswerBody answers the permission park r1 on agent w1.
func permissionAnswerBody() json.RawMessage {
	return json.RawMessage(`{"agent_id":"w1","request_id":"r1","behavior":"allow"}`)
}

// permissionCard is the open attention card for the permission park r1, targeted
// at target.
func permissionCard(target string) BoardItem {
	return BoardItem{
		ItemID:          "card-1",
		State:           "open",
		AnswerMechanism: "permission",
		ProducerID:      "s1",
		Target:          target,
		RequestID:       "r1",
		Payload:         "Bash: ls",
	}
}

var _ = ginkgo.Describe("answer_permission escalated tier", func() {
	var (
		ctx        context.Context
		supervisor *toolSupervisor
		board      *cardBoardStore
		logs       []string
		server     *RosterToolServer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		supervisor = &toolSupervisor{
			live:     make(chan Event, 64),
			question: permissionParkQuestion(),
		}
		board = &cardBoardStore{}
		logs = nil
		server = &RosterToolServer{
			Supervisor: supervisor,
			Board:      board,
			AnswerTier: fakeAnswerTier{
				tier: AnswerTier{
					Allowed:  false,
					Expected: "goal-mgr",
					Tier:     "goal",
					Answerer: "fleet-mgr",
					Reason:   "the goal manager owns 'Task One'",
				},
			},
			CallerResolver: fakeCallerResolver{
				callers: map[string]AnswerCaller{
					"fleet-mgr": liveManager("fleet", "Fleet Manager"),
					"goal-mgr":  liveManager("goal", "Goal One"),
					"topic-mgr": liveManager("topic", "Topic One"),
				},
			}.Resolve,
			Logf: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		}
	})

	ginkgo.It("accepts the Fleet Manager once the card is re-targeted to fleet", func() {
		board.items = []BoardItem{permissionCard("fleet")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
		gomega.Expect(logs).To(gomega.ContainElement(
			gomega.ContainSubstring("accepted on escalated card target"),
		))
		gomega.Expect(logs[len(logs)-1]).To(gomega.ContainSubstring(`target="fleet"`))
	})

	ginkgo.It("still accepts the expected goal manager", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  true,
				Expected: "goal-mgr",
				Tier:     "goal",
				Answerer: "goal-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		board.items = []BoardItem{permissionCard("fleet")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("accepts the topic manager once the card is re-targeted to its topic", func() {
		board.items = []BoardItem{permissionCard("topic:Topic One")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "topic-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("accepts the goal manager the card's current target names", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  false,
				Expected: "other-goal-mgr",
				Tier:     "goal",
				Answerer: "goal-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		board.items = []BoardItem{permissionCard("goal:Goal One")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("refuses a manager when the card carries no target", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  true,
				Expected: "goal-mgr",
				Tier:     "goal",
				Answerer: "goal-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		board.items = []BoardItem{permissionCard("")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("targeted at the operator"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses when the attention board cannot be read", func() {
		board.openErr = fmt.Errorf("store unavailable")
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("current target could not be read"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("store unavailable"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses when the park matches more than one open permission card", func() {
		board.items = []BoardItem{permissionCard("fleet"), permissionCard("operator")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("current target could not be read"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("ambiguous"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses a manager when the card's current target is the operator", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  true,
				Expected: "goal-mgr",
				Tier:     "goal",
				Answerer: "goal-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		board.items = []BoardItem{permissionCard("operator")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("targeted at the operator"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses a caller that is not the escalated target's manager", func() {
		board.items = []BoardItem{permissionCard("fleet")}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "topic-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("expected tier"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})
})

// pendingSupervisor answers through a real Pending registry, so a second answer
// to the same park is refused by pending.Resolve exactly as the daemon refuses it.
type pendingSupervisor struct {
	*toolSupervisor
	pending Pending
}

func (s *pendingSupervisor) Answer(
	ctx context.Context,
	_ string,
	requestID string,
	answer Answer,
) error {
	s.mutex.Lock()
	s.answerCalls++
	s.answered = append(s.answered, answer)
	s.mutex.Unlock()
	return s.pending.Resolve(ctx, requestID, answer)
}

var _ = ginkgo.Describe("answer_permission settles a park once", func() {
	var (
		ctx        context.Context
		supervisor *pendingSupervisor
		server     *RosterToolServer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		pending := NewPending()
		question := permissionParkQuestion()
		pending.Register(question.RequestID, *question)
		supervisor = &pendingSupervisor{
			toolSupervisor: &toolSupervisor{
				live:     make(chan Event, 64),
				question: question,
			},
			pending: pending,
		}
		server = &RosterToolServer{
			Supervisor: supervisor,
			AnswerTier: fakeAnswerTier{
				tier: AnswerTier{
					Allowed:  true,
					Expected: "goal-mgr",
					Tier:     "goal",
					Answerer: "goal-mgr",
					Reason:   "the goal manager owns 'Task One'",
				},
			},
			Logf: func(string, ...any) {},
		}
	})

	ginkgo.It("refuses a second answer after the first settled the park", func() {
		_, firstErr := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(firstErr).ToNot(gomega.HaveOccurred())
		_, secondErr := server.answerPermission(ctx, permissionAnswerBody(), "goal-mgr")
		gomega.Expect(secondErr).To(gomega.HaveOccurred())
		gomega.Expect(secondErr.Error()).To(gomega.ContainSubstring("already answered"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(2))
	})

	ginkgo.It("refuses a second answer on the escalated card target branch", func() {
		server.Board = &cardBoardStore{items: []BoardItem{permissionCard("fleet")}}
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  false,
				Expected: "goal-mgr",
				Tier:     "goal",
				Answerer: "fleet-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		server.CallerResolver = fakeCallerResolver{
			callers: map[string]AnswerCaller{"fleet-mgr": liveManager("fleet", "Fleet Manager")},
		}.Resolve
		_, firstErr := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(firstErr).ToNot(gomega.HaveOccurred())
		_, secondErr := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(secondErr).To(gomega.HaveOccurred())
		gomega.Expect(secondErr.Error()).To(gomega.ContainSubstring("already answered"))
	})

	ginkgo.It("refuses a second answer on the cannot-tell branch", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Tier:     AnswerTierCannotTell,
				Answerer: "fleet-mgr",
				Reason:   "the vault index could not be read",
			},
		}
		server.CallerResolver = fakeCallerResolver{
			callers: map[string]AnswerCaller{"fleet-mgr": liveManager("fleet", "Fleet Manager")},
		}.Resolve
		_, firstErr := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(firstErr).ToNot(gomega.HaveOccurred())
		_, secondErr := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(secondErr).To(gomega.HaveOccurred())
		gomega.Expect(secondErr.Error()).To(gomega.ContainSubstring("already answered"))
	})
})

var _ = ginkgo.Describe("answer_permission unreadable owner", func() {
	var (
		ctx        context.Context
		supervisor *toolSupervisor
		board      *cardBoardStore
		logs       []string
		server     *RosterToolServer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		supervisor = &toolSupervisor{
			live:     make(chan Event, 64),
			question: permissionParkQuestion(),
		}
		board = &cardBoardStore{items: []BoardItem{permissionCard("goal:Goal One")}}
		logs = nil
		server = &RosterToolServer{
			Supervisor: supervisor,
			Board:      board,
			AnswerTier: fakeAnswerTier{
				tier: AnswerTier{
					Tier:     AnswerTierCannotTell,
					Answerer: "fleet-mgr",
					Reason:   "the vault index could not be read",
				},
			},
			CallerResolver: fakeCallerResolver{
				callers: map[string]AnswerCaller{
					"fleet-mgr": liveManager("fleet", "Fleet Manager"),
					"task-only": {Registered: false, Branch: "task", Subject: "x", Live: true},
				},
				failures: map[string]string{
					"local-read-failed": "the session registry could not be read",
				},
			}.Resolve,
			Logf: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		}
	})

	ginkgo.It("records a live registered manager answer on cannot-tell", func() {
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("records a live registered manager answer for a question-kind park on cannot-tell", func() {
		supervisor.question = &Question{
			RequestID: "r1",
			Kind:      AnswerKindQuestion,
			ToolName:  "AskUserQuestion",
		}
		_, err := server.answerPermission(ctx, json.RawMessage(
			`{"agent_id":"w1","request_id":"r1","behavior":"allow","answers":{"Pick one":"alpha"}}`,
		), "fleet-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
	})

	ginkgo.It("logs an accepted cannot-tell answer with caller, worker and reason", func() {
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(logs).To(gomega.ContainElement(gomega.SatisfyAll(
			gomega.ContainSubstring("accepted on cannot-tell"),
			gomega.ContainSubstring(`caller="fleet-mgr"`),
			gomega.ContainSubstring(`worker="s1"`),
			gomega.ContainSubstring(`reason="the vault index could not be read"`),
		)))
	})

	ginkgo.It("refuses the parked worker on cannot-tell", func() {
		server.CallerResolver = fakeCallerResolver{
			callers: map[string]AnswerCaller{"s1": liveManager("goal", "Goal One")},
		}.Resolve
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("parked worker"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses an unregistered caller on cannot-tell", func() {
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "task-only")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("not a live registered manager session"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("refuses when the local manager read fails on cannot-tell", func() {
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "local-read-failed")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("local manager state could not be read"))
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
	})

	ginkgo.It("records a live registered manager answer when the tier probe fails", func() {
		server.AnswerTier = fakeAnswerTier{
			failure: "the answer-tier probe could not run: context deadline exceeded",
		}
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "fleet-mgr")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
		gomega.Expect(logs).To(gomega.ContainElement(gomega.SatisfyAll(
			gomega.ContainSubstring("accepted on cannot-tell"),
			gomega.ContainSubstring(`caller="fleet-mgr"`),
			gomega.ContainSubstring("context deadline exceeded"),
		)))
	})

	ginkgo.It("logs a refusal with worker, caller, expected tier and reason", func() {
		server.AnswerTier = fakeAnswerTier{
			tier: AnswerTier{
				Allowed:  false,
				Expected: "goal-mgr",
				Tier:     "goal",
				Answerer: "topic-mgr",
				Reason:   "the goal manager owns 'Task One'",
			},
		}
		server.CallerResolver = fakeCallerResolver{
			callers: map[string]AnswerCaller{"topic-mgr": liveManager("topic", "Topic One")},
		}.Resolve
		_, err := server.answerPermission(ctx, permissionAnswerBody(), "topic-mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(logs).To(gomega.ContainElement(gomega.SatisfyAll(
			gomega.ContainSubstring("WARNING: answer_permission refused"),
			gomega.ContainSubstring(`worker="s1"`),
			gomega.ContainSubstring(`caller="topic-mgr"`),
			gomega.ContainSubstring(`expected_tier="goal-mgr"`),
			gomega.ContainSubstring(`reason="`),
		)))
	})
})

var _ = ginkgo.Describe("answer_permission unreadable owner — local manager registration", func() {
	registration := func(callerID string) (string, string, string) {
		if callerID == "fleet-mgr" {
			return "Fleet Manager", "fleet", ""
		}
		return "", "", "no manager registration for " + callerID
	}

	ginkgo.It("counts a manager registration only when its session is live", func() {
		dead := false
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"fleet-mgr": {Name: "Fleet Manager", Alive: &dead},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "fleet-mgr")
		gomega.Expect(failure).To(gomega.ContainSubstring("not proven live"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("counts a manager registration only when its liveness is proven", func() {
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"fleet-mgr": {Name: "Fleet Manager", Alive: nil},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "fleet-mgr")
		gomega.Expect(failure).To(gomega.ContainSubstring("not proven live"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("counts a live registered manager", func() {
		alive := true
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"fleet-mgr": {Name: "Fleet Manager", Alive: &alive},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "fleet-mgr")
		gomega.Expect(failure).To(gomega.BeEmpty())
		gomega.Expect(caller).To(gomega.Equal(AnswerCaller{
			Registered: true, Branch: "fleet", Subject: "Fleet Manager", Live: true,
		}))
	})

	ginkgo.It("refuses an empty caller session id", func() {
		alive := true
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"fleet-mgr": {Name: "Fleet Manager", Alive: &alive},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "  ")
		gomega.Expect(failure).To(gomega.ContainSubstring("empty"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a caller whose manager registration cannot be read", func() {
		alive := true
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"fleet-mgr": {Name: "Fleet Manager", Alive: &alive},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "nobody")
		gomega.Expect(failure).To(gomega.ContainSubstring("registration could not be read"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a caller whose registration branch is not a manager tier", func() {
		alive := true
		reader := localAnswerCaller{
			registration: func(string) (string, string, string) {
				return "Task One", "task", ""
			},
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{
					"worker-1": {Name: "Task One", Alive: &alive},
				}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "worker-1")
		gomega.Expect(failure).To(gomega.ContainSubstring("not a manager tier"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("refuses when the session registry cannot be read", func() {
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return nil, false
			},
		}
		caller, failure := reader.resolve(context.Background(), "fleet-mgr")
		gomega.Expect(failure).To(gomega.ContainSubstring("session registry could not be read"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a caller the session registry does not list", func() {
		reader := localAnswerCaller{
			registration: registration,
			liveness: func() (map[string]sessionidentity.Entry, bool) {
				return map[string]sessionidentity.Entry{}, true
			},
		}
		caller, failure := reader.resolve(context.Background(), "fleet-mgr")
		gomega.Expect(failure).To(gomega.ContainSubstring("does not list the caller"))
		gomega.Expect(caller.Registered).To(gomega.BeFalse())
	})
})
