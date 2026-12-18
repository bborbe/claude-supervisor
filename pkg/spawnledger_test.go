// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ReadSpawnLedgerContext", func() {
	ginkgo.It("returns the indexed rows when the endpoint serves a JSON array", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[{"session_id":"s1","label":"Task One"}]`))
		}))
		defer server.Close()

		var errOut bytes.Buffer
		ledger := ReadSpawnLedgerContext(
			context.Background(), server.URL, time.Second, &errOut, nil,
		)
		gomega.Expect(ledger).To(gomega.HaveKey("s1"))
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("returns nil without a request when the context is already cancelled", func() {
		hit := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hit = true
			_, _ = w.Write([]byte(`[]`))
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var errOut bytes.Buffer
		ledger := ReadSpawnLedgerContext(ctx, server.URL, time.Second, &errOut, nil)
		gomega.Expect(ledger).To(gomega.BeNil())
		gomega.Expect(hit).To(gomega.BeFalse())
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("returns nil without logging when the context is cancelled mid-request", func() {
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()
		var errOut bytes.Buffer
		ledger := ReadSpawnLedgerContext(ctx, server.URL, 5*time.Second, &errOut, nil)
		gomega.Expect(ledger).To(gomega.BeNil())
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})
})
