// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
)

func TestGateAnswerCheckCore(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "gate-answer-check core suite")
}

func mustHome() string {
	home, err := os.UserHomeDir()
	gomega.Expect(err).To(gomega.BeNil())
	return home
}

var _ = ginkgo.Describe("the core ledger and hashes", func() {
	ginkgo.It("hashes a parked question the way the Python did", func() {
		question := map[string]any{
			"request_id": "req-1",
			"tool_name":  "Bash",
			"input":      map[string]any{"command": "git status"},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("21c6dd624e5e388ea99f28bc1c5df154704294ea0b7004d5a640ab8ca350a591"))
	})

	ginkgo.It("hashes HTML characters and integers the way the Python did", func() {
		question := map[string]any{
			"request_id": "req-2",
			"tool_name":  "Bash",
			"input": map[string]any{
				"command": "grep -E 'a<b>&c' f",
				"n":       json.Number("5"),
				"f":       5.0,
			},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("bbfd5c08fd92572bf2178b5987ea0138b71b1963478b78552789fed040d99717"))
	})

	ginkgo.It("hashes a pick card the way the Python did", func() {
		item := map[string]any{
			"item_id": "item-1",
			"payload": "pick — 1. a 2. b",
			"options": []any{map[string]any{"label": "a"}, map[string]any{"label": "b"}},
		}
		gomega.Expect(gateanswercheck.PickHash(item)).
			To(gomega.Equal("f70241f64869c091ccd1e24c891a881b223175d61c36dc3f60bc879afbac223b"))
	})

	ginkgo.It("handles typed containers and UseNumber decoding like Python json.dumps", func() {
		decoded, err := gateanswercheck.DecodeJSON([]byte(`{"b": 1, "a": ["x", "y"]}`))
		gomega.Expect(err).To(gomega.BeNil())
		question := map[string]any{"request_id": "r", "tool_name": "Bash", "input": decoded}
		typed := map[string]any{"request_id": "r", "tool_name": "Bash",
			"input": map[string]any{"b": json.Number("1"), "a": []string{"x", "y"}}}
		gomega.Expect(gateanswercheck.QuestionHash(typed)).To(gomega.Equal(gateanswercheck.QuestionHash(question)))
	})

	ginkgo.It("resolves identity only from the environment session id", func() {
		self, why := gateanswercheck.ResolveSelf("", map[string]string{})
		gomega.Expect(self).To(gomega.BeEmpty())
		gomega.Expect(why).To(gomega.ContainSubstring("CLAUDE_CODE_SESSION_ID"))
		self, why = gateanswercheck.ResolveSelf("11111111-1111-4111-8111-111111111111",
			map[string]string{"CLAUDE_CODE_SESSION_ID": "11111111-1111-4111-8111-111111111111"})
		gomega.Expect(why).To(gomega.BeEmpty())
		gomega.Expect(self).To(gomega.Equal("11111111-1111-4111-8111-111111111111"))
	})

	ginkgo.It("refuses a non-UUID ledger key and builds a UUID ledger path", func() {
		_, err := gateanswercheck.LedgerPath("../escape", "")
		gomega.Expect(err).NotTo(gomega.BeNil())
		path, err := gateanswercheck.LedgerPath("11111111-1111-4111-8111-111111111111", "/tmp/ledger")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(path).To(gomega.Equal("/tmp/ledger/11111111-1111-4111-8111-111111111111.json"))
	})

	ginkgo.It("round-trips a locked ledger and fails closed on an unreadable file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "11111111-1111-4111-8111-111111111111.json")
		ledger, err := gateanswercheck.OpenLedger(path)
		gomega.Expect(err).To(gomega.BeNil())
		ledger.Record("item-1", gateanswercheck.Entry{State: "checked", Verdict: gateanswercheck.Answerable, At: float64(time.Now().Unix())})
		gomega.Expect(ledger.Save()).To(gomega.Succeed())
		gomega.Expect(ledger.Close()).To(gomega.Succeed())
		reopened, err := gateanswercheck.OpenLedger(path)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reopened.Items["item-1"].State).To(gomega.Equal("checked"))
		gomega.Expect(reopened.Close()).To(gomega.Succeed())
		bad := filepath.Join(dir, "bad.json")
		gomega.Expect(os.WriteFile(bad, []byte("not-json"), 0o600)).To(gomega.Succeed())
		unreadable, err := gateanswercheck.OpenLedger(bad)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(unreadable.Items).To(gomega.BeNil())
		gomega.Expect(unreadable.Close()).To(gomega.Succeed())
	})

	ginkgo.It("confines the ledger directory override to state roots", func() {
		root := filepath.Join(mustHome(), ".claude", "state", "elsewhere")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", root)
		gomega.Expect(gateanswercheck.LedgerDir()).To(gomega.HaveSuffix(filepath.Join(".claude", "state", "elsewhere")))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", filepath.Join(mustHome(), ".claude"))
		gomega.Expect(gateanswercheck.LedgerDir()).To(gomega.HaveSuffix(filepath.Join("claude-supervisor", "gate-answer")))
	})

	ginkgo.It("builds answer argv and maps exit codes", func() {
		gomega.Expect(gateanswercheck.AnswerArgv(map[string]any{
			"item_id": "i", "verdict": gateanswercheck.Answerable, "kind": "permission",
		}, "")).To(gomega.Equal([]string{
			"claude-wrapper", "attention-answer", "answer", "i", "--by", "supervisor:gate-answerer", "--decision", "allow",
		}))
		state, delivery := gateanswercheck.LedgerStateForExit(3)
		gomega.Expect(state).To(gomega.Equal("answered"))
		gomega.Expect(delivery).To(gomega.Equal("unconfirmed"))
	})

	ginkgo.It("enforces the tier ceiling fail-closed", func() {
		verdict, why := gateanswercheck.TierCeiling(map[string]any{"tier": "operator", "reason": "prod"}, "manager")
		gomega.Expect(verdict).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(why).To(gomega.Equal("operator tier: prod"))
		verdict, why = gateanswercheck.TierCeiling(map[string]any{"tier": "manager"}, "allowlist")
		gomega.Expect(verdict).To(gomega.Equal(gateanswercheck.Skip))
		gomega.Expect(why).To(gomega.ContainSubstring("above this path's ceiling"))
		verdict, why = gateanswercheck.TierCeiling(map[string]any{}, "manager")
		gomega.Expect(verdict).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(why).To(gomega.ContainSubstring("unknown tier"))
	})
})
