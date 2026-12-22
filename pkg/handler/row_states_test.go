// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type stubRowStateBatchReader struct {
	request pkg.RowStateBatchRequest
	result  pkg.RowStateBatchResult
	err     error
}

func (s *stubRowStateBatchReader) ServeBatch(
	_ context.Context, request pkg.RowStateBatchRequest,
) (pkg.RowStateBatchResult, error) {
	s.request = request
	return s.result, s.err
}

func serveRowStates(
	reader handler.RowStateBatchReader, method, body string,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/row-states", strings.NewReader(body))
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	handler.RowStates(reader).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("RowStates", func() {
	It("answers the batch reader's result as JSON for a valid POST", func() {
		reader := &stubRowStateBatchReader{result: pkg.RowStateBatchResult{
			Rows: []pkg.RowStateResult{{
				Vault: "private-personal", Kind: "task", Name: "T",
				State: pkg.RowSessionStateLive, SessionType: pkg.RowSessionTypeHeadless,
			}},
		}}

		rec := serveRowStates(reader, http.MethodPost,
			`{"rows":[{"vault":"private-personal","kind":"task","name":"T"}]}`)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var got pkg.RowStateBatchResult
		Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
		Expect(got.Rows).To(HaveLen(1))
		Expect(got.Rows[0].State).To(Equal(pkg.RowSessionStateLive))
		Expect(reader.request.Rows).To(Equal([]pkg.RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "T"},
		}))
	})

	It("answers 405 with Allow: POST for a GET", func() {
		rec := serveRowStates(&stubRowStateBatchReader{}, http.MethodGet, "")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("POST"))
	})

	It("answers 400 for a malformed body and a malformed row", func() {
		rec := serveRowStates(&stubRowStateBatchReader{}, http.MethodPost, `not json`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))

		reader := &stubRowStateBatchReader{
			err: errors.Wrap(context.Background(), pkg.ErrInvalidRowStateRequest, "bad row"),
		}
		rec = serveRowStates(reader, http.MethodPost, `{"rows":[]}`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 503 when the route is not configured", func() {
		rec := serveRowStates(nil, http.MethodPost, `{"rows":[]}`)
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})
