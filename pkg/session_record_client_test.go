// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("sessionRecordWriter", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("posts the record to the session's own observed route with both headers", func() {
		var (
			gotPath    string
			gotToken   string
			gotSession string
			gotBody    ObservedRecord
		)
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, req *http.Request) {
				gotPath = req.URL.Path
				gotToken = req.Header.Get(ChildTokenHeader)
				gotSession = req.Header.Get(ChildSessionHeader)
				gomega.Expect(json.NewDecoder(req.Body).Decode(&gotBody)).To(gomega.Succeed())
				resp.WriteHeader(http.StatusOK)
			},
		))
		defer server.Close()

		writer := NewSessionRecordWriter(server.URL, nil)
		record := ObservedRecord{
			SessionID:   "abc",
			Activity:    ObservedActivityBusy,
			SessionType: "headless",
		}

		gomega.Expect(writer.Post(ctx, "tok-1", record)).To(gomega.Succeed())

		gomega.Expect(gotPath).To(gomega.Equal(SessionRecordPath + "/abc/observed"))
		gomega.Expect(gotToken).To(gomega.Equal("tok-1"))
		gomega.Expect(gotSession).To(gomega.Equal("abc"))
		gomega.Expect(gotBody.Activity).To(gomega.Equal(ObservedActivityBusy))
	})

	// A 403 is the store saying "you are not this session's writer", which is a
	// different repair from a malformed body or a store failure. It must not read
	// as a generic transport error.
	ginkgo.It("reports a 403 as ErrNotSessionWriter", func() {
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, _ *http.Request) {
				resp.WriteHeader(http.StatusForbidden)
			},
		))
		defer server.Close()

		writer := NewSessionRecordWriter(server.URL, nil)

		err := writer.Post(ctx, "stale", ObservedRecord{SessionID: "abc"})

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrNotSessionWriter)).To(gomega.BeTrue())
	})

	ginkgo.It("reports a 500 as a plain failure, not a refusal", func() {
		server := httptest.NewServer(http.HandlerFunc(
			func(resp http.ResponseWriter, _ *http.Request) {
				resp.WriteHeader(http.StatusInternalServerError)
			},
		))
		defer server.Close()

		writer := NewSessionRecordWriter(server.URL, nil)

		err := writer.Post(ctx, "tok", ObservedRecord{SessionID: "abc"})

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrNotSessionWriter)).To(gomega.BeFalse())
	})

	ginkgo.It("refuses to post when no endpoint is configured", func() {
		writer := NewSessionRecordWriter("", nil)

		err := writer.Post(ctx, "tok", ObservedRecord{SessionID: "abc"})

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses to post a record with no session id", func() {
		writer := NewSessionRecordWriter("http://127.0.0.1:1", nil)

		err := writer.Post(ctx, "tok", ObservedRecord{})

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
