// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The park site end to end: applyPolicy decides, consults the store, re-runs the
// tier probe and answers the park. These specs build a supervisor value directly
// because the decision is in-process state, not a process.
var _ = ginkgo.Describe("applyPolicy with a standing grant", func() {
	var (
		ctx         context.Context
		dir         string
		store       string
		scripts     *fakeScriptRunner
		log         *capturingPermissionLog
		sup         *supervisor
		parkedChild *child
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		store = ginkgo.GinkgoT().TempDir()
		scripts = &fakeScriptRunner{results: map[string]ScriptResult{
			permissionTierTestScript: managerTierProbe(),
		}}
		log = &capturingPermissionLog{}
		sup = &supervisor{
			ctx:      ctx,
			now:      libtime.NewCurrentDateTime(),
			store:    NewSessionStore(store),
			pending:  NewPending(),
			sessions: map[string]*child{},
			policy: SupervisorPolicy{
				Decider:        &PermissionDecider{Log: log, Now: libtime.NewCurrentDateTime()},
				StandingGrants: NewStandingGrantStore(dir),
				TierGuard: PermissionTierGuard{
					Scripts:              scripts,
					PermissionTierScript: permissionTierTestScript,
				},
			},
		}
		parkedChild = &child{id: "s1", now: libtime.NewCurrentDateTime(), session: Session{ID: "s1"}}
		sup.sessions["s1"] = parkedChild
	})

	writeGrant := func(cardID string) {
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "execute-goal.json"),
			[]byte(`{"key":"execute-goal","tool":"Skill",`+
				`"input":"{\"skill\":\"vault-cli:execute-goal\"}","card_id":"`+cardID+`"}`),
			0o600,
		)).To(gomega.Succeed())
	}

	park := func() Question {
		question := Question{
			RequestID: "r1",
			Kind:      AnswerKindPermission,
			ToolName:  "Skill",
			Input:     map[string]any{"skill": "vault-cli:execute-goal"},
		}
		sup.pending.Register(question.RequestID, question)
		return question
	}

	// SC1: a manager-tier park with a stored grant is released and the record
	// cites the grant's card id.
	ginkgo.It("releases a manager-tier park and records the grant's card id", func() {
		writeGrant("abc123")
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, park())).To(gomega.BeTrue())

		pending, err := sup.pending.Peek("r1")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeTrue())
		gomega.Expect(pending.Answer.Behavior).To(gomega.Equal("allow"))

		gomega.Expect(log.records).To(gomega.HaveLen(1))
		gomega.Expect(log.records[0].DecidedBy).To(gomega.Equal(DecidedByStandingGrant))
		gomega.Expect(log.records[0].GrantCardID).To(gomega.Equal("abc123"))
	})

	// SC2: a store file cannot release an operator-tier park.
	ginkgo.It("leaves an operator-tier park parked even with a store file", func() {
		scripts.results[permissionTierTestScript] = operatorTierProbe()
		writeGrant("abc123")
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, park())).To(gomega.BeFalse())

		pending, err := sup.pending.Peek("r1")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeFalse())
		gomega.Expect(log.records).To(gomega.HaveLen(1))
		gomega.Expect(log.records[0].DecidedBy).To(gomega.Equal(DecidedByEscalated))
	})

	// SC3: a file the reader cannot trust leaves the park parked.
	ginkgo.It("leaves the park parked when the store file is unusable", func() {
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "execute-goal.json"), []byte(`{not json`), 0o600,
		)).To(gomega.Succeed())
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, park())).To(gomega.BeFalse())

		pending, err := sup.pending.Peek("r1")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeFalse())
	})

	// SC3 (scope): the observed vitest command is released through the park
	// site against a scope grant, and a bypass shape is not. This is the
	// park-site seam rather than a live second daemon: a test daemon would
	// share the attention store, session registry and wake queue with the
	// operator's fleet, which the manager refused.
	const scope = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run"
	const observed = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run src/levels/level1-4.toolkit.test.ts 2>&1 | grep -E \"tail lanes|Test Files|Tests \" | head"
	const bypass = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run src/levels/level1-4.toolkit.test.ts | sort -ro/tmp/x"

	writeBashGrant := func(input string, cardID string) {
		body, err := json.Marshal(map[string]string{
			"key": "vitest", "tool": "Bash", "input": input, "card_id": cardID,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "vitest.json"), body, 0o600,
		)).To(gomega.Succeed())
	}

	bashPark := func(command string) Question {
		question := Question{
			RequestID: "r-bash",
			Kind:      AnswerKindPermission,
			ToolName:  "Bash",
			Input:     map[string]any{"command": command},
		}
		sup.pending.Register(question.RequestID, question)
		return question
	}

	ginkgo.It("releases the observed vitest command through the park site", func() {
		writeBashGrant(scope, "3030c01c")
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, bashPark(observed))).To(gomega.BeTrue())

		pending, err := sup.pending.Peek("r-bash")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeTrue())
		gomega.Expect(pending.Answer.Behavior).To(gomega.Equal("allow"))
		gomega.Expect(log.records).To(gomega.HaveLen(1))
		gomega.Expect(log.records[0].DecidedBy).To(gomega.Equal(DecidedByStandingGrant))
		gomega.Expect(log.records[0].GrantCardID).To(gomega.Equal("3030c01c"))
	})

	ginkgo.It("leaves the same command parked with no grant", func() {
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, bashPark(observed))).To(gomega.BeFalse())

		pending, err := sup.pending.Peek("r-bash")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeFalse())
		gomega.Expect(log.records).To(gomega.HaveLen(1))
		gomega.Expect(log.records[0].DecidedBy).To(gomega.Equal(DecidedByEscalated))
	})

	ginkgo.It("leaves a bypass shape parked with the grant present", func() {
		writeBashGrant(scope, "3030c01c")
		gomega.Expect(sup.applyPolicy(ctx, "s1", parkedChild, bashPark(bypass))).To(gomega.BeFalse())

		pending, err := sup.pending.Peek("r-bash")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(pending.Answered).To(gomega.BeFalse())
		gomega.Expect(log.records).To(gomega.HaveLen(1))
		gomega.Expect(log.records[0].DecidedBy).To(gomega.Equal(DecidedByEscalated))
	})
})
