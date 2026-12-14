// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The fallback policy: only a 400 unknown_filter may trigger the full-list read.
// A timeout is a fault — falling back there doubles the read's cost (5 s + 5 s,
// 54.6 MB) and reports one 10 s ceiling instead of two 5 s failures.
var _ = ginkgo.Describe("ListRunning fallback policy", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("issues exactly one request and fails fast when the filtered read times out", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery == "running=true" {
				time.Sleep(DefaultVaultAPITimeout + time.Second)
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		started := time.Now()
		rows, err := client.ListRunning(ctx, "task")
		elapsed := time.Since(started)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		// A timeout is an outage (classified as ErrVaultAPITimeout on master), never
		// the filter-unsupported sentinel that triggers the fallback.
		gomega.Expect(isVaultAPIOutage(err)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPITimeout)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIFilterUnsupported)).To(gomega.BeFalse())
		// One request: the filtered read. A second would be the 54.6 MB full list.
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
		// 4.5–6 s: the single 5 s deadline, never the doubled 10 s ceiling.
		gomega.Expect(elapsed).To(gomega.BeNumerically(">=", 4500*time.Millisecond))
		gomega.Expect(elapsed).To(gomega.BeNumerically("<=", 6*time.Second))
	})

	ginkgo.It("does not fall back when vault-api answers 500", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery == "running=true" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		rows, err := client.ListRunning(ctx, "task")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
	})

	ginkgo.It("falls back to the full list only when vault-api answers 400 unknown_filter", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery == "running=true" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"a","title":"A","running":true},{"id":"b","title":"B","running":false}]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		rows, err := client.ListRunning(ctx, "task")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A"))
		// Two requests: the refused filtered read, then the full list.
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(2))
	})

	ginkgo.It("keeps the body detail for a 400 that is not unknown_filter", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad_request","detail":"vault_list_unavailable"}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		rows, err := client.ListRunning(ctx, "task")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIFilterUnsupported)).To(gomega.BeFalse())
		// The body is read once: a non-unknown_filter 400 keeps its detail.
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vault_list_unavailable"))
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
	})
})
