// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("standing grants at the park site", func() {
	var (
		ctx     context.Context
		dir     string
		scripts *fakeScriptRunner
		guard   PermissionTierGuard
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		scripts = &fakeScriptRunner{results: map[string]ScriptResult{
			permissionTierTestScript: managerTierProbe(),
		}}
		guard = PermissionTierGuard{
			Scripts:              scripts,
			PermissionTierScript: permissionTierTestScript,
		}
	})

	writeGrant := func(name string, body string) {
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, name), []byte(body), 0o600,
		)).To(gomega.Succeed())
	}

	// The grant the store's own writer produces for a Skill call.
	skillGrant := func(key string, cardID string) string {
		return `{
  "key": "` + key + `",
  "tool": "Skill",
  "input": "{\"skill\":\"vault-cli:execute-goal\"}",
  "action": "Skill: execute-goal",
  "form": null,
  "card_id": "` + cardID + `",
  "granted_at": "2026-11-29T10:00:00+0100",
  "granted_by": "operator"
}`
	}

	skillQuestion := func() Question {
		return Question{
			RequestID: "r1",
			ToolName:  "Skill",
			Input:     map[string]any{"skill": "vault-cli:execute-goal"},
		}
	}

	ginkgo.Describe("Match", func() {
		ginkgo.It("finds a grant for the same tool and input", func() {
			writeGrant("execute-goal.json", skillGrant("execute-goal", "abc123"))
			grant, ok := NewStandingGrantStore(dir).Match(ctx, skillQuestion())
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(grant.Key).To(gomega.Equal("execute-goal"))
			gomega.Expect(grant.CardID).To(gomega.Equal("abc123"))
		})

		// The store's writer and this reader must not disagree on whitespace:
		// the operator's --input string is hand-written JSON.
		ginkgo.It("compares JSON inputs by value, not by whitespace", func() {
			writeGrant("execute-goal.json", `{
  "key": "execute-goal",
  "tool": "Skill",
  "input": "{ \"skill\" : \"vault-cli:execute-goal\" }",
  "card_id": "abc123"
}`)
			_, ok := NewStandingGrantStore(dir).Match(ctx, skillQuestion())
			gomega.Expect(ok).To(gomega.BeTrue())
		})

		ginkgo.It("matches a Bash grant on the command text", func() {
			writeGrant("ls.json", `{"key":"ls","tool":"Bash","input":"ls -la","card_id":"c1"}`)
			_, ok := NewStandingGrantStore(dir).Match(ctx, Question{
				ToolName: "Bash",
				Input:    map[string]any{"command": "ls -la"},
			})
			gomega.Expect(ok).To(gomega.BeTrue())
		})

		ginkgo.DescribeTable("ignores a store file it cannot trust",
			func(name string, body string) {
				writeGrant(name, body)
				_, ok := NewStandingGrantStore(dir).Match(ctx, skillQuestion())
				gomega.Expect(ok).To(gomega.BeFalse())
			},
			ginkgo.Entry("unreadable body", "execute-goal.json", `{not json`),
			ginkgo.Entry("key disagrees with the filename", "execute-goal.json",
				skillGrant("other-key", "abc123")),
			ginkgo.Entry("no card id", "execute-goal.json",
				`{"key":"execute-goal","tool":"Skill","input":"{\"skill\":\"vault-cli:execute-goal\"}"}`),
			ginkgo.Entry("no tool", "execute-goal.json",
				`{"key":"execute-goal","input":"{\"skill\":\"vault-cli:execute-goal\"}","card_id":"c"}`),
			ginkgo.Entry("no input", "execute-goal.json",
				`{"key":"execute-goal","tool":"Skill","card_id":"c"}`),
		)

		ginkgo.It("ignores a key shape the store's writer never produces", func() {
			writeGrant("Execute Goal.json", skillGrant("Execute Goal", "abc123"))
			_, ok := NewStandingGrantStore(dir).Match(ctx, skillQuestion())
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("ignores a grant for another tool", func() {
			writeGrant("execute-goal.json", `{
  "key":"execute-goal","tool":"Bash","input":"{\"skill\":\"vault-cli:execute-goal\"}","card_id":"c"}`)
			_, ok := NewStandingGrantStore(dir).Match(ctx, skillQuestion())
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("ignores a grant for another input", func() {
			writeGrant("execute-goal.json", skillGrant("execute-goal", "abc123"))
			_, ok := NewStandingGrantStore(dir).Match(ctx, Question{
				ToolName: "Skill",
				Input:    map[string]any{"skill": "vault-cli:plan-goal"},
			})
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("reports no grant when the directory is absent", func() {
			_, ok := NewStandingGrantStore(filepath.Join(dir, "missing")).Match(ctx, skillQuestion())
			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("standingGrantAllows", func() {
		ginkgo.It("releases a manager-tier call", func() {
			writeGrant("execute-goal.json", skillGrant("execute-goal", "abc123"))
			grant, ok := standingGrantAllows(
				ctx, NewStandingGrantStore(dir), guard, skillQuestion(),
			)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(grant.CardID).To(gomega.Equal("abc123"))
		})

		// SC2: a hand-written store entry cannot release an operator-only action.
		ginkgo.It("refuses an operator-tier call even with a matching store file", func() {
			scripts.results[permissionTierTestScript] = operatorTierProbe()
			writeGrant("execute-goal.json", skillGrant("execute-goal", "abc123"))
			_, ok := standingGrantAllows(
				ctx, NewStandingGrantStore(dir), guard, skillQuestion(),
			)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		// A guard that could not run must not release: Refusal fails closed.
		ginkgo.It("refuses when the tier guard is unwired", func() {
			writeGrant("execute-goal.json", skillGrant("execute-goal", "abc123"))
			_, ok := standingGrantAllows(
				ctx, NewStandingGrantStore(dir), PermissionTierGuard{}, skillQuestion(),
			)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("refuses when no store is configured", func() {
			_, ok := standingGrantAllows(ctx, nil, guard, skillQuestion())
			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RecordStandingGrant", func() {
		ginkgo.It("cites the grant's card id and names the actor", func() {
			log := &capturingPermissionLog{}
			decider := &PermissionDecider{Log: log}
			decider.RecordStandingGrant(ctx, "agent-1", PolicyContext{}, skillQuestion(),
				&StandingGrant{Key: "execute-goal", CardID: "abc123"})
			gomega.Expect(log.records).To(gomega.HaveLen(1))
			record := log.records[0]
			gomega.Expect(record.DecidedBy).To(gomega.Equal(DecidedByStandingGrant))
			gomega.Expect(record.GrantCardID).To(gomega.Equal("abc123"))
			gomega.Expect(record.Decision).NotTo(gomega.BeNil())
			gomega.Expect(*record.Decision).To(gomega.Equal("allow"))
		})
	})
})
