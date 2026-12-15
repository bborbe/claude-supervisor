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
		ctx   context.Context
		dir   string
		guard PermissionTierGuard
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		guard = PermissionTierGuard{}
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
			writeGrant("secret.json", `{"key":"secret","tool":"Bash","input":"cat ~/.netrc","card_id":"c1"}`)
			_, ok := standingGrantAllows(
				ctx, NewStandingGrantStore(dir), guard,
				Question{RequestID: "r1", ToolName: "Bash", Input: map[string]any{"command": "cat ~/.netrc"}},
			)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		// A grant whose live call classifies `operator` is never released: the store
		// file is a local fact, and the classifier is the gate.
		ginkgo.It("refuses a grant whose live call classifies operator", func() {
			writeGrant("secret.json", `{"key":"secret","tool":"Bash","input":"cat ~/.netrc","card_id":"c1"}`)
			_, ok := standingGrantAllows(
				ctx, NewStandingGrantStore(dir), PermissionTierGuard{},
				Question{RequestID: "r1", ToolName: "Bash", Input: map[string]any{"command": "cat ~/.netrc"}},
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

// The default store moved off the shared `~/.claude/state` root into the service
// state root. These specs pin the two halves that move depends on: the default is
// resolved per call (so XDG_STATE_HOME set in-process is honoured), and a grant
// written before the move is still read — an existing grant must not stop
// releasing its call because its file is one directory over.
var _ = ginkgo.Describe("standing grant default store", func() {
	var (
		ctx  context.Context
		home string
	)

	skillQuestion := func() Question {
		return Question{
			RequestID: "r1",
			ToolName:  "Skill",
			Input:     map[string]any{"skill": "vault-cli:execute-goal"},
		}
	}

	writeAt := func(dir, name, body string) {
		gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
	}

	grantJSON := func(cardID string) string {
		return `{"key":"execute-goal","tool":"Skill","input":"{\"skill\":\"vault-cli:execute-goal\"}","card_id":"` + cardID + `"}`
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		home = ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
	})

	ginkgo.It("resolves the default dir from XDG_STATE_HOME per call, not at init", func() {
		first := ginkgo.GinkgoT().TempDir()
		second := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", first)
		gomega.Expect(DefaultStandingPermissionStoreDir()).To(gomega.Equal(
			filepath.Join(first, "claude-supervisor", "standing-permissions")))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", second)
		gomega.Expect(DefaultStandingPermissionStoreDir()).To(gomega.Equal(
			filepath.Join(second, "claude-supervisor", "standing-permissions")))
	})

	ginkgo.It("falls back to ~/.local/state when XDG_STATE_HOME is unset", func() {
		gomega.Expect(DefaultStandingPermissionStoreDir()).To(gomega.Equal(
			filepath.Join(home, ".local", "state", "claude-supervisor", "standing-permissions")))
	})

	ginkgo.It("reads a grant from the legacy ~/.claude/state store when the default is used", func() {
		legacy := LegacyStandingPermissionStoreDir()
		gomega.Expect(legacy).To(gomega.Equal(
			filepath.Join(home, ".claude", "state", "standing-permissions")))
		writeAt(legacy, "execute-goal.json", grantJSON("legacy1"))

		grant, ok := NewStandingGrantStore("").Match(ctx, skillQuestion())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(grant.CardID).To(gomega.Equal("legacy1"))
	})

	ginkgo.It("prefers the current store over the legacy one", func() {
		writeAt(LegacyStandingPermissionStoreDir(), "execute-goal.json", grantJSON("legacy1"))
		writeAt(DefaultStandingPermissionStoreDir(), "execute-goal.json", grantJSON("current1"))

		grant, ok := NewStandingGrantStore("").Match(ctx, skillQuestion())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(grant.CardID).To(gomega.Equal("current1"))
	})

	ginkgo.It("gives an explicit dir no legacy fallback", func() {
		writeAt(LegacyStandingPermissionStoreDir(), "execute-goal.json", grantJSON("legacy1"))
		other := ginkgo.GinkgoT().TempDir()

		_, ok := NewStandingGrantStore(other).Match(ctx, skillQuestion())
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})
