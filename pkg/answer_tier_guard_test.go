// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// operatorQuestion classifies `operator` through the real classifier: a bare
// `kubectl` is `cluster-unknown-env`, because its environment cannot be resolved.
func operatorQuestion() *Question {
	return &Question{
		ToolName: "Bash",
		Input:    map[string]any{"command": "kubectl apply -f x.yaml"},
	}
}

// managerQuestion classifies `manager`: git is never `allowlist`.
func managerQuestion() *Question {
	return &Question{ToolName: "Bash", Input: map[string]any{"command": "git status"}}
}

var _ = ginkgo.Describe("RosterToolServer permission-tier guard on the answer path", func() {
	var (
		ctx        context.Context
		supervisor *toolSupervisor
		server     *RosterToolServer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		supervisor = &toolSupervisor{live: make(chan Event, 64)}
		server = &RosterToolServer{
			Supervisor: supervisor,
			// The answer path refuses a park whose owner tier cannot be read; these
			// specs measure the permission-tier guard, so the owner tier resolves to
			// the caller and the guard is the only gate under test.
			AnswerTier: fakeAnswerTier{
				tier: AnswerTier{
					Allowed:  true,
					Expected: "mgr-1",
					Tier:     "goal",
					Answerer: "mgr-1",
					Reason:   "the goal manager owns it",
				},
			},
		}
	})

	ginkgo.Describe("permissionTierRefusal", func() {
		// SC3 — an operator-tier park is refused, and the refusal names the reason.
		ginkgo.It("refuses an operator-tier park and names the reason", func() {
			refusal := server.permissionTierRefusal(ctx, operatorQuestion())
			gomega.Expect(refusal).To(gomega.ContainSubstring("operator-tier"))
			gomega.Expect(refusal).To(gomega.ContainSubstring("cluster-unknown-env"))
		})

		// The guard is not a blanket refusal: a manager-tier park is answerable.
		ginkgo.It("allows a manager-tier park", func() {
			gomega.Expect(server.permissionTierRefusal(ctx, managerQuestion())).To(gomega.BeEmpty())
		})

		ginkgo.It("allows an allowlist-tier park", func() {
			server.PermissionTierEntries = []permissiontier.AllowlistEntry{
				{Tool: "Bash", Prefix: "ls"},
			}
			gomega.Expect(server.permissionTierRefusal(ctx, &Question{
				ToolName: "Bash", Input: map[string]any{"command": "ls -la"},
			})).To(gomega.BeEmpty())
		})

		ginkgo.It("has no refusal when there is no park", func() {
			gomega.Expect(server.permissionTierRefusal(ctx, nil)).To(gomega.BeEmpty())
		})

		ginkgo.It("allows a manager-tier shell control block with a variable operand", func() {
			gomega.Expect(server.permissionTierRefusal(ctx, &Question{
				ToolName: "Bash",
				Input:    map[string]any{"command": `if [ "$r" != "0" ]; then echo x; fi`},
			})).To(gomega.BeEmpty())
		})

		ginkgo.It("refuses an own-daemon install inside a shell control block", func() {
			gomega.Expect(server.permissionTierRefusal(ctx, &Question{
				ToolName: "Bash",
				Input: map[string]any{
					"command": `if [ "$r" != "0" ]; then brew upgrade --cask claude-wrapper; fi`,
				},
			})).NotTo(gomega.BeEmpty())
		})

		// Every branch refuses: a guard that failed open would answer the very gate
		// it exists to protect.
		ginkgo.DescribeTable("refuses rather than allowing an unclassifiable park",
			func(question *Question) {
				gomega.Expect(server.permissionTierRefusal(ctx, question)).NotTo(gomega.BeEmpty())
			},
			ginkgo.Entry("prompt names no tool", &Question{ToolName: "", Input: map[string]any{}}),
			ginkgo.Entry("Bash prompt has no command", &Question{ToolName: "Bash", Input: map[string]any{}}),
			ginkgo.Entry("command cannot be taken apart", &Question{
				ToolName: "Bash", Input: map[string]any{"command": `echo "unterminated`},
			}),
		)
	})

	// The call site: answerPermission refuses BEFORE Supervisor.Answer settles the
	// park, so an operator-tier gate stays open on the board.
	ginkgo.Describe("answerPermission", func() {
		ginkgo.It("refuses an operator-tier park before the answer lands", func() {
			supervisor.question = &Question{
				RequestID: "r1", ToolName: "Bash",
				Input: map[string]any{"command": "kubectl apply -f x.yaml"},
			}
			_, err := server.answerPermission(ctx,
				json.RawMessage(`{"agent_id":"a1","request_id":"r1","behavior":"allow"}`), "")
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("operator-tier"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		ginkgo.It("answers a manager-tier park", func() {
			supervisor.question = &Question{
				RequestID: "r1", ToolName: "Bash",
				Input: map[string]any{"command": "git status"},
			}
			_, err := server.answerPermission(ctx,
				json.RawMessage(`{"agent_id":"a1","request_id":"r1","behavior":"allow"}`), "")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
		})

		// The selection the manager chose must reach the parked child. Without it the
		// child-side verdict carries `answers: null`, the child's schema rejects it,
		// and the worker stays parked while this call reports success.
		ginkgo.It("carries the manager's selection into the answered question park", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindQuestion, ToolName: "AskUserQuestion",
			}
			// The marker write must not reach the real attention state dir.
			ginkgo.GinkgoT().Setenv(AnswerMarkerDirEnv, ginkgo.GinkgoT().TempDir())

			_, err := server.answerPermission(ctx,
				json.RawMessage(
					`{"agent_id":"a1","request_id":"r1","behavior":"allow","answers":{"Pick one":"alpha"}}`,
				),
				"mgr-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(supervisor.answered).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.answered[0].Answers).
				To(gomega.Equal(map[string]string{"Pick one": "alpha"}))
		})

		// A question allow with no selection would re-create the defect one step
		// later, so it is refused before the park is settled.
		ginkgo.It("refuses a question allow that names no selection", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindQuestion, ToolName: "AskUserQuestion",
			}
			_, err := server.answerPermission(ctx,
				json.RawMessage(`{"agent_id":"a1","request_id":"r1","behavior":"allow"}`), "mgr-1")
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("answers"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// The bypass the reviewer named: an agent_id whose Question is manager-tier
		// paired with an operator-tier park's request_id must refuse, or the classified
		// park is not the answered one.
		ginkgo.It("refuses when the request_id does not match the parked prompt", func() {
			supervisor.question = &Question{
				RequestID: "other", ToolName: "Bash",
				Input: map[string]any{"command": "git status"},
			}
			_, err := server.answerPermission(ctx,
				json.RawMessage(`{"agent_id":"a1","request_id":"r1","behavior":"allow"}`), "")
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("does not match the parked prompt"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})
	})

	// SC1 — `answer_pending` was the second unguarded surface: a manager that
	// reached the park through it settled an operator-tier gate with no tier check.
	// The same park, answered on the same route, is refused.
	ginkgo.Describe("answerPending", func() {
		var mcp *MCPToolServer

		ginkgo.BeforeEach(func() {
			mcp = &MCPToolServer{
				Supervisor: supervisor,
				TierGuard:  PermissionTierGuard{},
			}
		})

		ginkgo.It("refuses an operator-tier park before the answer lands", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "kubectl apply -f x.yaml"},
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","behavior":"allow"}`))

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("answer_pending refused"))
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("operator-tier"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// The positive half: a guard that refused every answer would satisfy the
		// refusal assertion above and break the product.
		ginkgo.It("answers a manager-tier park", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git status"},
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","behavior":"allow"}`))

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
		})

		ginkgo.It("refuses when the request_id does not match the parked prompt", func() {
			supervisor.question = &Question{
				RequestID: "other", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git status"},
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","behavior":"allow"}`))

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("does not match the parked prompt"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// An empty guard still refuses an operator-tier park: the classifier is the
		// fail-closed half, and the allowlist only ever widens `manager`.
		ginkgo.It("refuses an operator-tier park with no allowlist entries", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "kubectl apply -f x.yaml"},
			}
			mcp.TierGuard = PermissionTierGuard{}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","behavior":"allow"}`))

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// A question-shaped body (`answers`, no behavior) sent at a readable
		// permission park must stay a refusal. Deriving the kind from the park made
		// it default to `allow` and settle the gate — a fail-open the registry's
		// shape-mismatch check used to prevent.
		ginkgo.It("refuses a question-shaped body at a permission park", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git status"},
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","answers":{"Pick one":"a"}}`))

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("answer_pending refused"))
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("permission request"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// A question park answered with neither a behavior nor answers settles the
		// park and reports success while the child receives `answers: null`.
		ginkgo.It("refuses a question park answered with no selection", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindQuestion, ToolName: "AskUserQuestion",
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1"}`))

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("answer_pending refused"))
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("answers"))
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(0))
		})

		// The positive half: a question park is not a permission gate: gating it
		// here would refuse a selection no arm has ever been tier-checked for.
		ginkgo.It("answers an AskUserQuestion park", func() {
			supervisor.question = &Question{
				RequestID: "r1", Kind: AnswerKindQuestion, ToolName: "AskUserQuestion",
			}

			_, err := mcp.answerPending(ctx,
				json.RawMessage(`{"session_id":"s1","request_id":"r1","answers":{"Pick one":"a"}}`))

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(supervisor.answerCalls).To(gomega.Equal(1))
		})
	})
})
