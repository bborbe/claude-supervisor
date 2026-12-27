// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("sessionRecordReader", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("decodes the session-record list route's liveness view", func() {
		var gotPath string
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, req *http.Request) {
				gotPath = req.URL.Path
				resp.Header().Set("Content-Type", "application/json")
				_, _ = resp.Write([]byte(
					`[{"session_id":"abc","live":true,"activity":"busy","age_seconds":5}]`,
				))
			},
		))
		defer server.Close()

		reader := NewSessionRecordReader(server.URL, nil)
		rows, err := reader.Records(ctx)

		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(gotPath).To(gomega.Equal(SessionRecordPath))
		gomega.Expect(rows).To(gomega.Equal([]SessionRecordLiveness{{
			SessionID: "abc",
			Live:      true,
			Activity:  "busy",
		}}))
	})

	ginkgo.It("reports a non-200 as an error, never an empty list", func() {
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, _ *http.Request) {
				resp.WriteHeader(http.StatusInternalServerError)
			},
		))
		defer server.Close()

		reader := NewSessionRecordReader(server.URL, nil)
		rows, err := reader.Records(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
	})

	ginkgo.It("reports a malformed body as an error, never an empty list", func() {
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, _ *http.Request) {
				resp.Header().Set("Content-Type", "application/json")
				_, _ = resp.Write([]byte(`not-json`))
			},
		))
		defer server.Close()

		reader := NewSessionRecordReader(server.URL, nil)
		rows, err := reader.Records(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
	})

	ginkgo.It("refuses to read when no endpoint is configured", func() {
		reader := NewSessionRecordReader("", nil)

		rows, err := reader.Records(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeNil())
	})
})
