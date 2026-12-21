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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type reconcileStub struct {
	calls int
	reply string
	err   error
}

func (r *reconcileStub) Serve(_ context.Context, body []byte) ([]byte, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, pkg.ErrInvalidReconcileRequest
	}
	if r.reply == "" {
		return []byte(`{"result":"noop","action":"none"}`), nil
	}
	return []byte(r.reply), nil
}

func serveReconcile(method, body string, reconciler handler.RowReconciler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/reconcile", strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Reconcile(reconciler).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Reconcile", func() {
	It("answers 200 with the result JSON", func() {
		stub := &reconcileStub{reply: `{"result":"opened","action":"open","name":"T"}`}
		rec := serveReconcile(http.MethodPost, `{"vault":"v","kind":"task","name":"T"}`, stub)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		var result map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &result)).To(Succeed())
		Expect(result).To(HaveKeyWithValue("result", "opened"))
		Expect(stub.calls).To(Equal(1))
	})

	It("answers 400 for a body that is not JSON", func() {
		stub := &reconcileStub{}
		rec := serveReconcile(http.MethodPost, `nope`, stub)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 405 for a non-POST method", func() {
		stub := &reconcileStub{}
		rec := serveReconcile(http.MethodGet, ``, stub)
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(stub.calls).To(Equal(0))
	})

	It("answers 415 for a non-JSON content type", func() {
		stub := &reconcileStub{}
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/reconcile",
			strings.NewReader(`{"vault":"v","kind":"task","name":"T"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		handler.Reconcile(stub).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(stub.calls).To(Equal(0))
	})

	It("answers 403 for a non-loopback caller and runs nothing", func() {
		stub := &reconcileStub{}
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/reconcile",
			strings.NewReader(`{"vault":"v","kind":"task","name":"T"}`))
		req.Host = "example.com"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.Reconcile(stub).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusForbidden))
		Expect(stub.calls).To(Equal(0))
	})

	It("answers 500 when no reconciler is wired", func() {
		rec := serveReconcile(http.MethodPost, `{"vault":"v","kind":"task","name":"T"}`, nil)
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})
})
