// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type stubRowStateReader struct {
	request pkg.RowStateRequest
	result  pkg.RowStateResult
	err     error
}

func (s *stubRowStateReader) Serve(
	_ context.Context, request pkg.RowStateRequest,
) (pkg.RowStateResult, error) {
	s.request = request
	return s.result, s.err
}

func rowStateRequest(method, vault, kind, name string) *http.Request {
	query := url.Values{}
	if vault != "" {
		query.Set("vault", vault)
	}
	if kind != "" {
		query.Set("kind", kind)
	}
	if name != "" {
		query.Set("name", name)
	}
	req := httptest.NewRequest(method, "/api/1.0/row-state?"+query.Encode(), nil)
	req.Host = "localhost"
	return req
}

func serveRowState(reader handler.RowStateReader, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.RowState(reader).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("RowState", func() {
	It("answers the reader's result as JSON for a valid GET", func() {
		reader := &stubRowStateReader{result: pkg.RowStateResult{
			Vault: "private-personal", Kind: "task", Name: "T", SessionID: "s1",
			State: pkg.RowSessionStateLive, SessionType: pkg.RowSessionTypeHeadless,
		}}

		rec := serveRowState(reader, rowStateRequest(http.MethodGet, "private-personal", "task", "T"))

		Expect(rec.Code).To(Equal(http.StatusOK))
		var got pkg.RowStateResult
		Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
		Expect(got.State).To(Equal(pkg.RowSessionStateLive))
		Expect(got.SessionType).To(Equal(pkg.RowSessionTypeHeadless))
		Expect(reader.request.Vault).To(Equal("private-personal"))
		Expect(reader.request.Kind).To(Equal("task"))
		Expect(reader.request.Name).To(Equal("T"))
	})

	It("refuses a non-loopback host with 403 before the method", func() {
		req := rowStateRequest(http.MethodGet, "private-personal", "task", "T")
		req.Host = "example.com"

		rec := serveRowState(&stubRowStateReader{}, req)

		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("refuses a non-GET method with 405 and Allow: GET", func() {
		rec := serveRowState(&stubRowStateReader{}, rowStateRequest(http.MethodPost, "private-personal", "task", "T"))

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("GET"))
	})

	It("answers 400 for a malformed request", func() {
		reader := &stubRowStateReader{
			err: errors.Wrapf(context.Background(), pkg.ErrInvalidRowStateRequest, "bad kind"),
		}

		rec := serveRowState(reader, rowStateRequest(http.MethodGet, "private-personal", "widget", "T"))

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 200 with state unknown for a measurement failure", func() {
		reader := &stubRowStateReader{result: pkg.RowStateResult{
			Vault: "private-personal", Kind: "task", Name: "T",
			State: pkg.RowSessionStateUnknown, Detail: "registry unreadable",
		}}

		rec := serveRowState(reader, rowStateRequest(http.MethodGet, "private-personal", "task", "T"))

		Expect(rec.Code).To(Equal(http.StatusOK))
		var got pkg.RowStateResult
		Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
		Expect(got.State).To(Equal(pkg.RowSessionStateUnknown))
		Expect(got.Detail).To(ContainSubstring("registry unreadable"))
	})
})
