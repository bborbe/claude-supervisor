// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("worker-question", func() {
	ginkgo.It("posts a card with the store's legal producer kind and answer mechanism", func() {
		var gotPath string
		var gotBody map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"item_id":"0123456789abcdef0123456789abcdef"}`))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)

		deps := workerQuestionDeps()
		itemID, why := deps.PostCard(
			"sess-1", "Which branch?", []string{"feat/a", "feat/b"}, "tu-1", 30*time.Second,
		)
		gomega.Expect(why).To(gomega.BeEmpty())
		gomega.Expect(itemID).To(gomega.Equal("0123456789abcdef0123456789abcdef"))
		gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/attention"))
		// ⚠️ The store refuses `producer_kind: worker` (`unknown producerKind 'worker'`) and
		// refuses options without `answer_mechanism: message` (`options are only allowed on a
		// message item`) — both were a 400, so the question never became a card.
		gomega.Expect(gotBody["producer_kind"]).To(gomega.Equal("session"))
		gomega.Expect(gotBody["answer_mechanism"]).To(gomega.Equal("message"))
		gomega.Expect(gotBody["interrupt_class"]).To(gomega.Equal("pick"))
		gomega.Expect(gotBody["options"]).To(gomega.HaveLen(2))
	})
})
