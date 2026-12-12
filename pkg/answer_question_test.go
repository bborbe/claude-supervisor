// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The failure these specs pin is a delivery failure, so they assert the payload
// the CHILD receives — not that a helper returned a string.
var _ = ginkgo.Describe("question deny message", func() {
	ginkgo.Describe("QuestionDenyMessage", func() {
		ginkgo.It("folds the chosen label into a manager-voiced message", func() {
			// The shape a manager actually sent on 2026-12-11: deny plus an
			// `answers` map, and no message. The answers map is dropped by
			// verdictForMessage, so this is the only place the label can survive.
			got := QuestionDenyMessage(
				AnswerKindQuestion, "deny",
				map[string]string{"Which option?": "option-a"}, "",
			)
			gomega.Expect(got).To(gomega.Equal(ManagerPrefix + " option-a"))
		})

		ginkgo.It("keeps an explicit message verbatim, never adding a second prefix", func() {
			// The board path writes its own voiced message; a second prefix there
			// would be a doubled provenance claim.
			got := QuestionDenyMessage(
				AnswerKindQuestion, "deny",
				map[string]string{"Which option?": "option-a"},
				ManagerPrefix+" option-b",
			)
			gomega.Expect(got).To(gomega.Equal(ManagerPrefix + " option-b"))
		})

		ginkgo.It("renders a multi-question selection in a stable order", func() {
			// Map iteration order would otherwise make the same answer read
			// differently on every delivery.
			answers := map[string]string{"second question": "b", "first question": "a"}
			for range 20 {
				gomega.Expect(QuestionDenyMessage(AnswerKindQuestion, "deny", answers, "")).
					To(gomega.Equal(ManagerPrefix + " a, b"))
			}
		})

		ginkgo.It("leaves a permission park's deny alone", func() {
			got := QuestionDenyMessage(AnswerKindPermission, "deny", nil, "prod write refused")
			gomega.Expect(got).To(gomega.Equal("prod write refused"))
		})

		ginkgo.It("leaves an allow alone", func() {
			got := QuestionDenyMessage(AnswerKindQuestion, "allow", map[string]string{"q": "a"}, "")
			gomega.Expect(got).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("QuestionSelectionRefusal", func() {
		ginkgo.It("refuses a question deny carrying neither answers nor a message", func() {
			// This is the exact call that produced the bare refusal: without a
			// carrier the worker reads `denied by claude-wrapper` and nothing else.
			refusal := QuestionSelectionRefusal(AnswerKindQuestion, "deny", nil, "")
			gomega.Expect(refusal).To(gomega.ContainSubstring("denied by claude-wrapper"))
			gomega.Expect(refusal).To(gomega.ContainSubstring("answers"))
			gomega.Expect(refusal).To(gomega.ContainSubstring("message"))
		})

		ginkgo.It("admits a question deny that carries answers", func() {
			gomega.Expect(QuestionSelectionRefusal(
				AnswerKindQuestion, "deny", map[string]string{"q": "a"}, "",
			)).To(gomega.BeEmpty())
		})

		ginkgo.It("admits a question deny that carries a message", func() {
			gomega.Expect(QuestionSelectionRefusal(
				AnswerKindQuestion, "deny", nil, ManagerPrefix+" a",
			)).To(gomega.BeEmpty())
		})

		ginkgo.It("still refuses an allow with no selection", func() {
			gomega.Expect(QuestionSelectionRefusal(AnswerKindQuestion, "allow", nil, "")).
				To(gomega.ContainSubstring("answers"))
		})

		// An omitted behavior with answers is the long-standing `answers`-only
		// shape and must keep working; with no answers it delivers `answers: null`
		// and the worker stays parked while the caller is told it answered.
		ginkgo.It("refuses an omitted behavior with no selection", func() {
			gomega.Expect(QuestionSelectionRefusal(AnswerKindQuestion, "", nil, "")).
				To(gomega.ContainSubstring("answers"))
		})

		ginkgo.It("admits an answers-only answer", func() {
			gomega.Expect(QuestionSelectionRefusal(
				AnswerKindQuestion, "", map[string]string{"q": "a"}, "",
			)).To(gomega.BeEmpty())
		})

		// An unknown verdict carries no selection either — left through, it settles
		// the park and reports success.
		ginkgo.It("refuses an unknown behavior with no selection", func() {
			gomega.Expect(QuestionSelectionRefusal(AnswerKindQuestion, "maybe", nil, "")).
				To(gomega.ContainSubstring("maybe"))
		})

		ginkgo.It("never refuses a permission park", func() {
			gomega.Expect(QuestionSelectionRefusal(AnswerKindPermission, "deny", nil, "")).
				To(gomega.BeEmpty())
		})
	})
})

// This is the criterion's own evidence shape: the tool_result the child renders
// for a manager's answer, built from the Answer the answer route now produces.
var _ = ginkgo.Describe("a manager's answer reaches the child", func() {
	params := json.RawMessage(`{"name":"permission_prompt","arguments":{
		"tool_name":"AskUserQuestion",
		"tool_use_id":"tu-1",
		"input":{"questions":[{"question":"SC4 routing probe — which option should this probe record?",
			"header":"Probe",
			"options":[{"label":"option-a","description":"a"},{"label":"option-b","description":"b"}],
			"multiSelect":false}]}}}`)

	ginkgo.It("carries the prefix and the chosen option in the deny", func() {
		answers := map[string]string{
			"SC4 routing probe — which option should this probe record?": "option-a",
		}
		answer := Answer{
			Kind:     AnswerKindQuestion,
			Behavior: "deny",
			Answers:  answers,
			Message:  QuestionDenyMessage(AnswerKindQuestion, "deny", answers, ""),
		}
		verdict := (&MCPServer{}).verdictForAnswer(pollResult{
			Kind:     string(answer.Kind),
			Behavior: answer.Behavior,
			Answers:  answer.Answers,
			Message:  answer.Message,
		}, params)

		var decoded struct {
			Behavior string `json:"behavior"`
			Message  string `json:"message"`
		}
		gomega.Expect(json.Unmarshal([]byte(verdict), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded.Behavior).To(gomega.Equal("deny"))
		gomega.Expect(decoded.Message).To(gomega.HavePrefix(ManagerPrefix))
		gomega.Expect(decoded.Message).To(gomega.ContainSubstring("option-a"))
	})

	ginkgo.It("leaves a bare wrapper refusal bare", func() {
		// A deny nobody sent — the timeout and unanswered arms — must not gain the
		// prefix, or a worker could not tell a manager's answer from a refusal.
		verdict := verdictForMessage("deny", "")
		var decoded struct {
			Message string `json:"message"`
		}
		gomega.Expect(json.Unmarshal([]byte(verdict), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded.Message).To(gomega.Equal("denied by claude-wrapper"))
		gomega.Expect(decoded.Message).ToNot(gomega.ContainSubstring(ManagerPrefix))
	})
})
