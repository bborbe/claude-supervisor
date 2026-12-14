// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// fakeTerminator records the body it was handed and answers a fixed result.
type fakeTerminator struct {
	bodies []string
	out    string
	err    error
}

func (t *fakeTerminator) TerminateSession(
	_ context.Context, body []byte,
) ([]byte, error) {
	t.bodies = append(t.bodies, string(body))
	if t.err != nil {
		return nil, t.err
	}
	return []byte(t.out), nil
}

// serveTerminate issues one request to the terminate route.
func serveTerminate(
	method, body string, terminator handler.SessionTerminator,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/terminate", strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Terminate(terminator).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Terminate route", func() {
	It("writes the terminator's JSON verbatim", func() {
		terminator := &fakeTerminator{out: `{"result":"terminated"}`}

		rec := serveTerminate(http.MethodPost, `{"session_id":"a"}`, terminator)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		Expect(rec.Body.String()).To(Equal(`{"result":"terminated"}`))
		Expect(terminator.bodies).To(Equal([]string{`{"session_id":"a"}`}))
	})

	It("answers 400 for a malformed request", func() {
		terminator := &fakeTerminator{
			err: errors.Wrapf(context.Background(), pkg.ErrInvalidTerminateRequest, "bad body"),
		}

		rec := serveTerminate(http.MethodPost, `{}`, terminator)

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 500 for an internal fault", func() {
		terminator := &fakeTerminator{
			err: errors.Errorf(context.Background(), "registry exploded"),
		}

		rec := serveTerminate(http.MethodPost, `{"session_id":"a"}`, terminator)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	It("answers 500 when the route is not wired", func() {
		rec := serveTerminate(http.MethodPost, `{"session_id":"a"}`, nil)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	// The fleet routes' shared gate: a non-POST and a non-JSON request are
	// refused before the terminator sees anything.
	It("refuses a non-POST method", func() {
		terminator := &fakeTerminator{out: `{}`}

		rec := serveTerminate(http.MethodGet, "", terminator)

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(terminator.bodies).To(BeEmpty())
	})

	It("refuses a non-JSON request", func() {
		terminator := &fakeTerminator{out: `{}`}
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/terminate", strings.NewReader("x"))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()

		handler.Terminate(terminator).ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(terminator.bodies).To(BeEmpty())
	})
})
