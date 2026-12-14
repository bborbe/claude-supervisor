// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// asRowReader asserts the store also exposes the per-id route.
func asRowReader(client HeartbeatStore) HeartbeatRowReader {
	reader, ok := client.(HeartbeatRowReader)
	gomega.Expect(ok).To(gomega.BeTrue(), "NewHeartbeatClient must implement HeartbeatRowReader")
	return reader
}

var _ = ginkgo.Describe("heartbeatClient.Row", func() {
	ctx := context.Background()

	ginkgo.It("reads one row on 200 and percent-encodes the id into the path", func() {
		var seenPath string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenPath = r.URL.EscapedPath()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"session_id":"abc","live":true,"source":"mcp-timer"}`))
		}))
		defer server.Close()

		row, found, err := asRowReader(NewHeartbeatClient(server.URL, nil)).Row(ctx, "abc/../x")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.SessionID).To(gomega.Equal("abc"))
		gomega.Expect(row.Live).To(gomega.BeTrue())
		gomega.Expect(seenPath).To(gomega.HavePrefix(HeartbeatPath + "/"))
		gomega.Expect(strings.Contains(seenPath, "/../")).To(gomega.BeFalse())
	})

	ginkgo.It("answers found=false with no error on the store's 404", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer server.Close()

		_, found, err := asRowReader(NewHeartbeatClient(server.URL, nil)).Row(ctx, "abc")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("returns an error on a non-404 failure, never 'no row'", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		_, found, err := asRowReader(NewHeartbeatClient(server.URL, nil)).Row(ctx, "abc")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
