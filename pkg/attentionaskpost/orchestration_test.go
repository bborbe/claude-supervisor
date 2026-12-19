// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("PostQuestion", func() {
	ginkgo.It("posts the body and returns the decoded item", func() {
		var gotBody map[string]any
		var gotAuth, gotContentType string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotContentType = r.Header.Get("Content-Type")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"item_id":"abc123"}`))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "tok")
		item, err := attentionaskpost.PostQuestion(context.Background(), attentionaskpost.PostQuestionBody{
			ProducerID:      "prod-1",
			ProducerKind:    "session",
			LivenessRef:     "owner:sid-1",
			DedupKey:        "dedup-1",
			InterruptClass:  "question",
			Payload:         "ask",
			AnswerMechanism: "message",
			OperatorOnly:    true,
			Options:         []attentionaskpost.Option{{Label: "yes", Recommended: true}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(item["item_id"]).To(gomega.Equal("abc123"))
		gomega.Expect(gotAuth).To(gomega.Equal("Bearer tok"))
		gomega.Expect(gotContentType).To(gomega.Equal("application/json"))
		gomega.Expect(gotBody["producer_id"]).To(gomega.Equal("prod-1"))
		gomega.Expect(gotBody["operator_only"]).To(gomega.Equal(true))
		options := gotBody["options"].([]any)
		gomega.Expect(options).To(gomega.HaveLen(1))
		gomega.Expect(options[0].(map[string]any)["label"]).To(gomega.Equal("yes"))
	})

	ginkgo.It("returns a StoreHTTPError on a non-2xx reply", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad body"))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		_, err := attentionaskpost.PostQuestion(context.Background(), attentionaskpost.PostQuestionBody{ProducerID: "p"})
		gomega.Expect(err).To(gomega.HaveOccurred())
		httpErr, ok := attentionaskpost.AsStoreHTTPError(err)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(httpErr.Code).To(gomega.Equal(400))
		gomega.Expect(httpErr.Body).To(gomega.Equal("bad body"))
	})
})
