// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("HTTP readers", func() {
	var client *http.Client
	ctx := context.Background()

	ginkgo.BeforeEach(func() {
		client = &http.Client{}
	})

	ginkgo.It("WrapperHandle prefers the ledger's wrapper_session_id", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gomega.Expect(r.URL.Path).To(gomega.Equal("/api/1.0/session-ledger/s1"))
			_, _ = w.Write([]byte(`{"wrapper_session_id": "w-9"}`))
		}))
		defer server.Close()
		gomega.Expect(WrapperHandle(ctx, client, server.URL, "s1")).To(gomega.Equal("w-9"))
	})

	ginkgo.It("WrapperHandle falls back to the session id when the ledger has no handle", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"wrapper_session_id": ""}`))
		}))
		defer server.Close()
		gomega.Expect(WrapperHandle(ctx, client, server.URL, "s1")).To(gomega.Equal("s1"))
	})

	ginkgo.It("WrapperRecord reads the wrapper route under the resolved handle", func() {
		var gotPath string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			switch r.URL.Path {
			case "/api/1.0/session-ledger/s1":
				_, _ = w.Write([]byte(`{"wrapper_session_id": "w-9"}`))
			case "/api/1.0/sessions/w-9":
				_, _ = w.Write([]byte(`{"state": "idle", "pending_turns": 0}`))
			}
		}))
		defer server.Close()
		record := WrapperRecord(ctx, client, server.URL, server.URL, "s1")
		gomega.Expect(record["state"]).To(gomega.Equal("idle"))
		gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/sessions/w-9"))
	})

	ginkgo.It("WrapperRecord returns nil on an HTTP error", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		gomega.Expect(WrapperRecord(ctx, client, server.URL, server.URL, "s1")).To(gomega.BeNil())
	})

	ginkgo.It("OpenCards filters to the session's open cards", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items": [
				{"item_id": "a", "producer_id": "s1", "state": "open"},
				{"item_id": "b", "producer_id": "s1", "state": "answered"},
				{"item_id": "c", "producer_id": "s2", "state": "open"}
			]}`))
		}))
		defer server.Close()
		cards, ok := OpenCards(ctx, client, server.URL, "s1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(cards).To(gomega.HaveLen(1))
		gomega.Expect(cards[0]["item_id"]).To(gomega.Equal("a"))
	})

	ginkgo.It("OpenCards accepts a bare list payload", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[{"item_id": "a", "producer_id": "s1", "state": "open"}]`))
		}))
		defer server.Close()
		cards, ok := OpenCards(ctx, client, server.URL, "s1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(cards).To(gomega.HaveLen(1))
	})

	ginkgo.It("OpenCards treats an unrecognised payload as unreadable", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"error": "boom"}`))
		}))
		defer server.Close()
		cards, ok := OpenCards(ctx, client, server.URL, "s1")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(cards).To(gomega.BeNil())
	})

	ginkgo.It("FetchJSON times out after FetchTimeout", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}))
		defer server.Close()
		start := time.Now()
		_, ok := FetchJSON(ctx, client, server.URL)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(time.Since(start)).To(gomega.BeNumerically("<", FetchTimeout+2*time.Second))
	})

	ginkgo.It("OpenCards treats an HTTP error as unreadable", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer server.Close()
		_, ok := OpenCards(ctx, client, server.URL, "s1")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})
