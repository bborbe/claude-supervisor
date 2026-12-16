// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// roundTripFunc lets a test fail the transport without a real socket, so the
// request count proves the fallback never fired on a transport error.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// The projection fallback policy: only a 400 unknown_filter may trigger the
// full-list read. A timeout, a 5xx or a transport error is a fault — falling
// back there doubles the read's cost (5 s + 5 s, 54.6 MB) and reports one 10 s
// ceiling instead of two 5 s failures.
var _ = ginkgo.Describe("ListFields fallback policy", func() {
	var ctx context.Context
	fields := []string{"id", "title"}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("issues exactly one request and fails fast when the projection read times out", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery != "" {
				time.Sleep(DefaultVaultAPITimeout + time.Second)
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		started := time.Now()
		rows, err := client.ListFields(ctx, "task", fields)
		elapsed := time.Since(started)

		// One request: the projection read. A second would be the 54.6 MB full list.
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPITimeout)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIFilterUnsupported)).To(gomega.BeFalse())
		// 4.5–6 s: the single 5 s deadline, never the doubled 10 s ceiling.
		gomega.Expect(elapsed).To(gomega.BeNumerically(">=", 4500*time.Millisecond))
		gomega.Expect(elapsed).To(gomega.BeNumerically("<=", 6*time.Second))
	})

	ginkgo.It("does not fall back when vault-api answers 500", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery != "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		rows, err := client.ListFields(ctx, "task", fields)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
	})

	ginkgo.It("does not fall back on a transport error", func() {
		var calls atomic.Int64
		client := HTTPVaultAPIClient{
			BaseURL: "http://vault-api.invalid",
			Timeout: DefaultVaultAPITimeout,
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls.Add(1)
					return nil, &net.OpError{
						Op:  "dial",
						Net: "tcp",
						Err: syscall.ECONNREFUSED,
					}
				}),
			},
		}
		rows, err := client.ListFields(ctx, "task", fields)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIConnectionRefused)).To(gomega.BeTrue())
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(1))
	})

	ginkgo.It("falls back to the full list only when vault-api answers 400 unknown_filter", func() {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RawQuery != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"a","title":"A"},{"id":"b","title":"B"}]}`))
		}))
		defer server.Close()

		client := HTTPVaultAPIClient{BaseURL: server.URL, Timeout: DefaultVaultAPITimeout}
		rows, err := client.ListFields(ctx, "task", fields)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A"))
		// Two requests: the refused projection read, then the full list.
		gomega.Expect(calls.Load()).To(gomega.BeEquivalentTo(2))
	})
})
