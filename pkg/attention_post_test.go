// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = ginkgo.Describe("the attention poster", func() {
	var bodies []map[string]any

	newStore := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			bodies = append(bodies, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"item_id":"item-1"}`)
		}))
	}

	ginkgo.BeforeEach(func() { bodies = nil })

	ginkgo.It("carries the options and the deadline a pick card needs", func() {
		server := newStore()
		defer server.Close()
		poster := pkg.NewAttentionPoster(server.URL, server.Client())

		_, err := poster.Post(context.Background(), pkg.AttentionPostRequest{
			ProducerID:     "s1",
			ProducerKind:   "worker",
			InterruptClass: "pick",
			Payload:        "Which branch?",
			Options: []pkg.AttentionOption{
				{Label: "feat/a"},
				{Label: "feat/b"},
			},
			ExpiresAt: "2026-12-13T18:00:00+00:00",
		})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(bodies).To(gomega.HaveLen(1))

		options, ok := bodies[0]["options"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "options must reach the store")
		gomega.Expect(options).To(gomega.HaveLen(2))
		gomega.Expect(bodies[0]["expires_at"]).To(gomega.Equal("2026-12-13T18:00:00+00:00"))
		gomega.Expect(options[0]).To(gomega.HaveKeyWithValue("label", "feat/a"))
		gomega.Expect(options[0]).To(gomega.HaveKeyWithValue("recommended", false))
	})

	ginkgo.It("omits an absent option list, deadline, context and risk rather than sending them empty", func() {
		server := newStore()
		defer server.Close()
		poster := pkg.NewAttentionPoster(server.URL, server.Client())

		_, err := poster.Post(context.Background(), pkg.AttentionPostRequest{
			ProducerID:     "s1",
			ProducerKind:   "worker",
			InterruptClass: "notify",
			Payload:        "something happened",
		})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(bodies).To(gomega.HaveLen(1))
		for _, key := range []string{"options", "expires_at", "context", "risk"} {
			gomega.Expect(bodies[0]).NotTo(gomega.HaveKey(key), "%s must be omitted, not sent empty", key)
		}
	})
})
