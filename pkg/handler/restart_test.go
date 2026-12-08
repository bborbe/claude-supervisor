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

// restartFakeRestarter answers a fixed reply or error.
type restartFakeRestarter struct {
	out []byte
	err error
}

func (f *restartFakeRestarter) RestartSession(
	context.Context, json.RawMessage,
) ([]byte, error) {
	return f.out, f.err
}

var _ = Describe("Restart", func() {
	restartRequest := func() *http.Request {
		req := httptest.NewRequest(
			http.MethodPost, "/api/1.0/restart", strings.NewReader(`{"session_id":"s1"}`),
		)
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		return req
	}

	It("answers 400 with the refusal token when the restarter refuses", func() {
		refusal := errors.Wrap(
			context.Background(), pkg.ErrRestartRefused, "held-session: s1 is held",
		)
		rec := httptest.NewRecorder()
		handler.Restart(&restartFakeRestarter{err: refusal}).ServeHTTP(rec, restartRequest())
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(ContainSubstring("held-session"))
	})

	It("answers 500 for an internal fault", func() {
		rec := httptest.NewRecorder()
		handler.Restart(&restartFakeRestarter{
			err: errors.Errorf(context.Background(), "ledger write failed"),
		}).ServeHTTP(rec, restartRequest())
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	It("writes the reply verbatim on success", func() {
		rec := httptest.NewRecorder()
		handler.Restart(&restartFakeRestarter{out: []byte(`{"session_id":"s1"}`)}).
			ServeHTTP(rec, restartRequest())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(`{"session_id":"s1"}`))
	})
})
