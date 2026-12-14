// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/attention-answer.py` before this port.
var _ = ginkgo.Describe("answer", func() {
	ginkgo.Describe("MessageAnswerFields", func() {
		item := Item{Options: []Option{{Label: "done"}, {Label: "not now"}}}

		ginkgo.It("sends nothing when no decision was given", func() {
			fields, refusal := MessageAnswerFields(item, "")
			gomega.Expect(fields).To(gomega.BeNil())
			gomega.Expect(refusal).To(gomega.BeEmpty())
		})

		ginkgo.It("stores a verdict as a decision", func() {
			for _, verdict := range []string{"allow", "deny"} {
				fields, refusal := MessageAnswerFields(item, verdict)
				gomega.Expect(refusal).To(gomega.BeEmpty())
				gomega.Expect(fields).To(gomega.Equal(map[string]any{"decision": verdict}))
			}
		})

		ginkgo.It("stores a card's own label as an option answer", func() {
			fields, refusal := MessageAnswerFields(item, "done")
			gomega.Expect(refusal).To(gomega.BeEmpty())
			gomega.Expect(fields).To(gomega.Equal(map[string]any{
				"answer": map[string]any{"kind": "option", "value": "done"},
			}))
		})

		ginkgo.It("refuses a value that is neither, naming both sets", func() {
			_, refusal := MessageAnswerFields(item, "nope")
			gomega.Expect(refusal).To(gomega.Equal(
				`"nope" is neither a decision (allow|deny) nor one of this card's options (done, not now)`))
		})

		ginkgo.It("says so when the card declares no options at all", func() {
			_, refusal := MessageAnswerFields(Item{}, "done")
			gomega.Expect(refusal).To(gomega.Equal(
				`"done" is not a decision (allow|deny), and this card declares no options to match it against`))
		})
	})

	ginkgo.Describe("OperatorReservedPayloadRefusal", func() {
		ginkgo.It("refuses a reserved form for a lower arm", func() {
			got := OperatorReservedPayloadRefusal(
				Item{Payload: "please approve: ship it"}, "goal-manager")
			gomega.Expect(got).To(gomega.Equal("operator-only ask: the payload carries `approve:`"))
		})

		ginkgo.It("refuses a reserved action for a lower arm", func() {
			got := OperatorReservedPayloadRefusal(Item{Payload: "merge PR 5"}, "goal-manager")
			gomega.Expect(got).To(gomega.Equal("operator-only action: the payload names `merge`"))
		})

		ginkgo.It("leaves an ordinary pick to the arm that owns it", func() {
			got := OperatorReservedPayloadRefusal(Item{Payload: "just a question"}, "goal-manager")
			gomega.Expect(got).To(gomega.BeEmpty())
		})

		ginkgo.It("never refuses the operator's own arm", func() {
			got := OperatorReservedPayloadRefusal(Item{Payload: "merge PR 5"}, "operator")
			gomega.Expect(got).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("StoreErrorCode", func() {
		ginkgo.It("reads the store's error code", func() {
			gomega.Expect(StoreErrorCode([]byte(`{"error":{"code":"ITEM_CLOSED"}}`))).
				To(gomega.Equal("ITEM_CLOSED"))
		})

		ginkgo.It("returns empty rather than guessing on an unreadable body", func() {
			for _, body := range []string{``, `not json`, `{"error":"boom"}`, `{}`} {
				gomega.Expect(StoreErrorCode([]byte(body))).To(gomega.BeEmpty(), body)
			}
		})
	})

	ginkgo.Describe("AnswerConflictLine", func() {
		ginkgo.It("names ITEM_CLOSED without inventing a cause", func() {
			line := AnswerConflictLine("i1", StoreCodeItemClosed, "send", "")
			gomega.Expect(line).To(gomega.HavePrefix("ITEM_CLOSED: i1 left the queue"))
			gomega.Expect(line).To(gomega.HaveSuffix("do not send"))
			gomega.Expect(line).To(gomega.ContainSubstring("the store does not record why"))
		})

		ginkgo.It("names ALREADY_ANSWERED as another arm's verdict", func() {
			gomega.Expect(AnswerConflictLine("i1", StoreCodeAlreadyAnswered, "send", "")).
				To(gomega.Equal("ALREADY_ANSWERED: i1 already has a verdict from another arm; do not send"))
		})

		ginkgo.It("reads the grace window as time-bounded, not terminal", func() {
			line := AnswerConflictLine("i1", StoreCodeManagerTierAnswerGrace, "send", "goal-manager")
			gomega.Expect(line).To(gomega.ContainSubstring("time-bounded refusal, not a terminal one"))
			gomega.Expect(line).To(gomega.ContainSubstring("goal-manager may not answer it yet"))
		})

		ginkgo.It("falls back to LOST, asserting no cause at all", func() {
			line := AnswerConflictLine("i1", "", "send", "")
			gomega.Expect(line).To(gomega.HavePrefix("LOST: i1 was not answered by this arm"))
			gomega.Expect(line).To(gomega.ContainSubstring("cannot say whether"))
		})
	})

	ginkgo.It("warns that the answer cannot be corrected", func() {
		var out bytes.Buffer
		PrintFinality("i1", &out)
		gomega.Expect(out.String()).To(gomega.Equal(
			"FINAL: i1 is now answered -- the store refuses a second verdict (ALREADY_ANSWERED), " +
				"so a wrong or empty answer cannot be corrected. Read the record back before " +
				"reporting this gate settled.\n"))
	})

	// The regression this file exists for: `resolved_by` and `invocation_id` name the same
	// binding through different channels, and the store refuses a body carrying both unless
	// they agree (`attention-controller` `answerResolver`). Measured 2026-12-13: every held
	// permission card answered by this arm returned
	// `400 VALIDATION_ERROR: resolved_by "…" and invocation_id "…" name different invocations`,
	// and the claim-mismatch retry 400'd the same way, so no held card could be answered.
	ginkgo.Describe("PostAnswer wire body", func() {
		// capture returns the decoded body this arm POSTs, so the assertion is on the wire
		// shape rather than on a struct that could hide the disagreement.
		capture := func(resolvedBy string, options ...AnswerOptions) map[string]any {
			var posted map[string]any
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(body, &posted)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"answered_at":"2026-12-13T22:00:00Z","answered_by":"arm"}`))
				}))
			defer server.Close()
			_, err := PostAnswer(
				context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second},
				"i1", "arm", resolvedBy, "allow", nil, options...,
			)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			return posted
		}

		ginkgo.It("sends invocation_id alone, letting the store derive the resolver", func() {
			posted := capture("session-1", AnswerOptions{InvocationID: "inv-1"})
			gomega.Expect(posted).To(gomega.HaveKeyWithValue("invocation_id", "inv-1"))
			gomega.Expect(posted).NotTo(gomega.HaveKey("resolved_by"),
				"a body carrying both is refused 400 by the store's answerResolver")
		})

		ginkgo.It("sends resolved_by when no claim exists", func() {
			posted := capture("session-1")
			gomega.Expect(posted).To(gomega.HaveKeyWithValue("resolved_by", "session-1"))
			gomega.Expect(posted).NotTo(gomega.HaveKey("invocation_id"))
		})

		ginkgo.It("still sends the verdict and the arm", func() {
			posted := capture("session-1", AnswerOptions{InvocationID: "inv-1"})
			gomega.Expect(posted).To(gomega.HaveKeyWithValue("answered_by", "arm"))
			gomega.Expect(posted).To(gomega.HaveKeyWithValue("decision", "allow"))
		})
	})

	ginkgo.Describe("StoreExplanation", func() {
		ginkgo.It("names the store's code and message, so a 400 is not a bare status", func() {
			body := []byte(`{"error":{"code":"VALIDATION_ERROR","message":` +
				`"resolved_by \"s\" and invocation_id \"i\" name different invocations"}}`)
			gomega.Expect(StoreExplanation(body)).To(gomega.Equal(
				`VALIDATION_ERROR: resolved_by "s" and invocation_id "i" name different invocations`))
		})

		ginkgo.It("returns empty rather than guessing on an unreadable body", func() {
			gomega.Expect(StoreExplanation([]byte("not json"))).To(gomega.BeEmpty())
			gomega.Expect(StoreExplanation([]byte(`{"error":{}}`))).To(gomega.BeEmpty())
		})
	})
})
