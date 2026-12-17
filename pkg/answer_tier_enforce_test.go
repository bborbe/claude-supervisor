// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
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
			Supervisor:       supervisor,
			Scripts:          scripts,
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

	ginkgo.It("does not refuse on cannot-tell", func() {
		scripts.results[answerTierEnforceScript] = ScriptResult{
			ExitCode: 1,
			Stdout: `{"allowed":false,"expected":"","tier":"cannot-tell",` +
				`"answerer":"spawner","reason":"the registry could not be read"}`,
		}
		_, err := server.answerPermission(
			ctx, json.RawMessage(answerTierEnforceBody), "spawner",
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
