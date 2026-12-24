// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answerdrain_test

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/answerdrain"
)

var errFake = stderrors.New("store unreachable")

type fakeDrainer struct {
	items []answerdrain.Item
	err   error
	got   string
}

func (f *fakeDrainer) Drain(_ context.Context, session string) ([]answerdrain.Item, error) {
	f.got = session
	return f.items, f.err
}

var _ = ginkgo.Describe("answer-drain", func() {
	ginkgo.It("drains the session's answers from the payload and renders them", func() {
		d := &fakeDrainer{items: []answerdrain.Item{{
			ItemID:   "item-1",
			AnswerID: "answer-1",
			Answer:   &answerdrain.Answer{Kind: "option", Value: "the board"},
		}}}
		var out bytes.Buffer
		code := answerdrain.Run(
			context.Background(),
			strings.NewReader(`{"session_id":"sess-1","source":"resume"}`),
			&out,
			d,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(d.got).To(gomega.Equal("sess-1"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("attention answers drained for this session (1):"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("- item=item-1 answer_id=answer-1: option: the board"))
	})

	ginkgo.It("fails open on an empty session, bad payload or drain error", func() {
		failing := &fakeDrainer{err: errFake}
		var out bytes.Buffer
		gomega.Expect(answerdrain.Run(
			context.Background(), strings.NewReader(`{"session_id":"s"}`), &out, failing,
		)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.BeEmpty())

		out.Reset()
		gomega.Expect(answerdrain.Run(
			context.Background(), strings.NewReader(`not json`), &out, failing,
		)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.BeEmpty())

		out.Reset()
		gomega.Expect(answerdrain.Run(
			context.Background(), strings.NewReader(`{"session_id":""}`), &out, failing,
		)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("renders multi-question, permission and skip answers", func() {
		multi := answerdrain.Item{
			ItemID:   "m",
			AnswerID: "a",
			Answers: []answerdrain.QuestionAnswer{
				{Question: "Q1", Answer: answerdrain.Answer{Kind: "option", Value: "a"}},
				{Question: "Q2", Answer: answerdrain.Answer{Kind: "text", Value: "hello"}},
			},
		}
		gomega.Expect(answerdrain.RenderItem(multi)).To(gomega.Equal(
			"- item=m answer_id=a: Q1: option: a; Q2: text: hello",
		))
		decision := answerdrain.Item{ItemID: "p", AnswerID: "b", Decision: "allow"}
		gomega.Expect(answerdrain.RenderItem(decision)).To(gomega.ContainSubstring("allow"))
		skip := answerdrain.Item{
			ItemID: "s", AnswerID: "c", Answer: &answerdrain.Answer{Kind: "skip"},
		}
		gomega.Expect(answerdrain.RenderItem(skip)).To(gomega.ContainSubstring("skip"))
	})

	ginkgo.It("lists held answers by session, claims and consumes each over HTTP", func() {
		var historyQuery, claimBody, consumeBody string
		claimed := map[string]string{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/history":
				historyQuery = r.URL.RawQuery
				_, _ = w.Write([]byte(`[
					{"item_id":"held-1","state":"open","answer_id":"aid-1","answered_at":"2026-12-24T00:00:00Z","answer":{"kind":"option","value":"the board"}},
					{"item_id":"answered-2","state":"answered","answer_id":"aid-2","answered_at":"2026-12-24T00:00:00Z","answer":{"kind":"option","value":"done"}},
					{"item_id":"open-3","state":"open","answered_at":null}
				]`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/claim-answer"):
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				claimBody = r.URL.Path + " " + body["answer_id"] + " " + body["session_id"]
				token := "tok-" + body["answer_id"]
				claimed[body["answer_id"]] = token
				_, _ = w.Write([]byte(`{"claim_token":"` + token + `"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/consume-answer"):
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				consumeBody = r.URL.Path + " " + body["answer_id"] + " " + body["claim_token"]
				if claimed[body["answer_id"]] != body["claim_token"] {
					w.WriteHeader(http.StatusConflict)
					return
				}
				_, _ = w.Write([]byte(`{"item_id":"held-1","answer_id":"aid-1"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		ginkgo.DeferCleanup(srv.Close)

		items, err := answerdrain.HTTPDrainer{StoreURL: srv.URL}.Drain(context.Background(), "sess-1")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(items).To(gomega.HaveLen(1))
		gomega.Expect(items[0].ItemID).To(gomega.Equal("held-1"))
		gomega.Expect(historyQuery).To(gomega.ContainSubstring("producer_id=sess-1"))
		gomega.Expect(claimBody).To(gomega.Equal("/api/1.0/attention/held-1/claim-answer aid-1 sess-1"))
		gomega.Expect(consumeBody).To(gomega.Equal("/api/1.0/attention/held-1/consume-answer aid-1 tok-aid-1"))
	})
})
