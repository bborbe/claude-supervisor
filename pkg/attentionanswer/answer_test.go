// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"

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
})
