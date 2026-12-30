// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

// harness builds Deps with every seam defaulted to the "nothing unusual" arm, so each spec can
// override exactly the one seam it is about.
type harness struct {
	env        map[string]string
	payload    map[string]any
	ledger     map[string]workerquestion.LedgerRecord
	ledgerOK   bool
	sessionID  string
	postID     string
	postWhy    string
	answer     string
	answerer   string
	terminal   string
	stderr     bytes.Buffer
	recorded   []map[string]any
	markerCall []string
}

func newHarness() *harness {
	return &harness{
		env:       map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli"},
		ledger:    map[string]workerquestion.LedgerRecord{"s1": {}},
		ledgerOK:  true,
		sessionID: "s1",
		postID:    "item-1",
		payload: map[string]any{
			"tool_name":   "AskUserQuestion",
			"tool_use_id": "tu-1",
			"tool_input": map[string]any{
				"questions": []any{map[string]any{
					"question": "Which branch?",
					"options":  []any{map[string]any{"label": "feat/a"}, map[string]any{"label": "feat/b"}},
				}},
			},
		},
	}
}

func (h *harness) deps() workerquestion.Deps {
	return workerquestion.Deps{
		Env:    func(k string) string { return h.env[k] },
		Now:    func() time.Time { return time.Unix(1800000000, 0).UTC() },
		Stdin:  readerFor(h.payload),
		Stderr: &h.stderr,
		LoadLedger: func() (map[string]workerquestion.LedgerRecord, bool) {
			return h.ledger, h.ledgerOK
		},
		SessionID: func(map[string]any) string { return h.sessionID },
		PostCard: func(string, string, []string, string, time.Duration) (string, string) {
			return h.postID, h.postWhy
		},
		Poll: func(string, time.Time) (string, string, string) {
			return h.answer, h.answerer, h.terminal
		},
		WriteMarker: func(sid, answerer string) bool {
			h.markerCall = append(h.markerCall, sid+"|"+answerer)
			return true
		},
		Record: func(entry map[string]any) { h.recorded = append(h.recorded, entry) },
	}
}

func readerFor(payload map[string]any) *bytes.Reader {
	if payload == nil {
		return bytes.NewReader(nil)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return bytes.NewReader(nil)
	}
	return bytes.NewReader(body)
}

func lastReason(h *harness) string {
	if len(h.recorded) == 0 {
		return ""
	}
	reason, _ := h.recorded[len(h.recorded)-1]["reason"].(string)
	return reason
}

func lastDecision(h *harness) string {
	if len(h.recorded) == 0 {
		return ""
	}
	decision, _ := h.recorded[len(h.recorded)-1]["decision"].(string)
	return decision
}

var _ = ginkgo.Describe("the router", func() {
	ginkgo.It("denies with the question's own label when a manager answered", func() {
		h := newHarness()
		h.answer, h.answerer, h.terminal = "option: feat/b", "supervisor:gate-answerer", "answered"
		gomega.Expect(workerquestion.Main(context.Background(), h.deps())).To(gomega.Equal(workerquestion.ExitDeny))
		gomega.Expect(h.stderr.String()).To(gomega.Equal("Manager answer, via supervisor: feat/b"))
		gomega.Expect(h.markerCall).To(gomega.Equal([]string{"s1|supervisor:gate-answerer"}))
	})

	ginkgo.It("refuses the question when nobody answered in time", func() {
		h := newHarness()
		h.answer, h.terminal = "", "timeout"
		gomega.Expect(workerquestion.Main(context.Background(), h.deps())).To(gomega.Equal(workerquestion.ExitDeny))
		gomega.Expect(lastReason(h)).To(gomega.Equal("no_covering_manager"))
		gomega.Expect(lastDecision(h)).To(gomega.Equal("deny"))
		gomega.Expect(h.stderr.String()).To(gomega.Equal(workerquestion.TimeoutRefusalMessage(workerquestion.DefaultTimeout)))
		gomega.Expect(h.stderr.String()).To(gomega.ContainSubstring("not answered within 17m0s"))
		gomega.Expect(h.stderr.String()).NotTo(gomega.ContainSubstring(workerquestion.RelayPrefix))
		gomega.Expect(h.markerCall).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps an unusable answer out of the coverage count", func() {
		h := newHarness()
		h.answer, h.terminal = "option: something-else", "answered"
		gomega.Expect(workerquestion.Main(context.Background(), h.deps())).To(gomega.Equal(workerquestion.ExitAllow))
		gomega.Expect(lastReason(h)).To(gomega.Equal("answer-named-no-option"))
	})

	ginkgo.It("fails open on every refusal", func() {
		cases := []struct {
			name   string
			mutate func(*harness)
			reason string
		}{
			{"kill switch", func(h *harness) { h.env["SUPERVISOR_WORKER_QUESTION_ROUTING"] = "off" }, "kill-switch"},
			{"no session", func(h *harness) { h.sessionID = "" }, "no-session"},
			{"invalid id", func(h *harness) { h.sessionID = "../escape" }, "invalid-session-id"},
			{"manager", func(h *harness) {
				h.ledger = map[string]workerquestion.LedgerRecord{"s1": {Role: "manager"}}
			}, "not-a-worker"},
			{"human", func(h *harness) {
				h.ledger = map[string]workerquestion.LedgerRecord{"s1": {Role: "human"}}
			}, "operator-session"},
			{"headless", func(h *harness) {
				h.ledger = map[string]workerquestion.LedgerRecord{"s1": {Mode: "headless"}}
			}, "headless-session"},
			{"not a tab", func(h *harness) { h.env["CLAUDE_CODE_ENTRYPOINT"] = "sdk-cli" }, "not-a-tab-session"},
			{"ledger unreadable", func(h *harness) { h.ledgerOK = false }, "ledger-unreadable"},
			{"post failed", func(h *harness) { h.postID = "" }, "post-failed"},
			{"wizard", func(h *harness) {
				h.payload["tool_input"] = map[string]any{"questions": []any{
					map[string]any{"question": "a", "options": []any{map[string]any{"label": "x"}}},
					map[string]any{"question": "b", "options": []any{map[string]any{"label": "y"}}},
				}}
			}, "not-a-single-question"},
			{"no options", func(h *harness) {
				h.payload["tool_input"] = map[string]any{"questions": []any{
					map[string]any{"question": "a"},
				}}
			}, "no-options"},
		}
		for _, c := range cases {
			h := newHarness()
			c.mutate(h)
			gomega.Expect(workerquestion.Main(context.Background(), h.deps())).To(
				gomega.Equal(workerquestion.ExitAllow), c.name,
			)
			gomega.Expect(lastReason(h)).To(gomega.Equal(c.reason), c.name)
			gomega.Expect(h.stderr.String()).To(gomega.BeEmpty(), c.name)
		}
	})

	ginkgo.It("ignores a tool that is not AskUserQuestion", func() {
		h := newHarness()
		h.payload["tool_name"] = "Bash"
		gomega.Expect(workerquestion.Main(context.Background(), h.deps())).To(gomega.Equal(workerquestion.ExitAllow))
		gomega.Expect(h.recorded).To(gomega.BeEmpty())
	})

	ginkgo.It("clamps the poll budget so the hook finishes inside its manifest timeout", func() {
		gomega.Expect(workerquestion.MaxBudget).To(gomega.Equal(1020 * time.Second))
		gomega.Expect(strings.TrimSpace("")).To(gomega.BeEmpty())
	})
})
