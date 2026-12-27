// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type fakeSessionTabs struct {
	attach *pkg.SessionTabAttachResult
	closed []int
	err    error
}

func (f *fakeSessionTabs) Attach(context.Context, string) (*pkg.SessionTabAttachResult, error) {
	return f.attach, f.err
}

func (f *fakeSessionTabs) Detach(context.Context, string) ([]int, error) { return f.closed, f.err }

var _ = Describe("session tab routes", func() {
	var origin string
	BeforeEach(func() { origin = "" })

	serve := func(tabs pkg.SessionTabs, method, action string) *httptest.ResponseRecorder {
		srv := handler.Session(nil, nil, pkg.NewSessionLocks(), handler.SessionExtras{SessionTabs: tabs})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/1.0/sessions/s1/"+action, nil)
		req.Host = "127.0.0.1:18090"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		srv.ServeHTTP(rec, req)
		return rec
	}

	It("answers an attach with the pane and whether it was opened", func() {
		rec := serve(&fakeSessionTabs{
			attach: &pkg.SessionTabAttachResult{PaneID: 7, Opened: true},
		}, http.MethodPost, "attach")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"session_id":"s1","pane_id":7,"opened":true}`))
	})

	It("answers a detach with the closed panes", func() {
		rec := serve(&fakeSessionTabs{closed: []int{7}}, http.MethodPost, "detach")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"session_id":"s1","closed_panes":[7]}`))
	})

	for _, action := range []string{"attach", "detach"} {
		It(action+" maps a refusal, a gone session and a failure", func() {
			refusal := &pkg.SessionTabRefusedError{Token: pkg.SessionTabNotDtach, Reason: "why"}
			rec := serve(&fakeSessionTabs{err: refusal}, http.MethodPost, action)
			Expect(rec.Code).To(Equal(http.StatusConflict))
			Expect(rec.Body.String()).To(ContainSubstring("not-dtach: why"))

			gone := &pkg.SessionTabRefusedError{Token: pkg.SessionTabGone, Reason: "ended"}
			rec = serve(&fakeSessionTabs{err: gone}, http.MethodPost, action)
			Expect(rec.Code).To(Equal(http.StatusNotFound))

			rec = serve(&fakeSessionTabs{err: errors.New("boom")}, http.MethodPost, action)
			Expect(rec.Code).To(Equal(http.StatusBadGateway))
			Expect(rec.Body.String()).To(ContainSubstring(action + "-failed"))
		})

		It(action+" refuses a foreign web page and accepts the daemon's own", func() {
			tabs := &fakeSessionTabs{attach: &pkg.SessionTabAttachResult{}}
			origin = "https://evil.example"
			Expect(serve(tabs, http.MethodPost, action).Code).To(Equal(http.StatusForbidden))
			origin = "http://127.0.0.1:18090"
			Expect(serve(tabs, http.MethodPost, action).Code).To(Equal(http.StatusOK))
		})

		It(action+" rejects a non-POST and an unwired daemon", func() {
			Expect(serve(&fakeSessionTabs{}, http.MethodGet, action).Code).
				To(Equal(http.StatusMethodNotAllowed))
			Expect(serve(nil, http.MethodPost, action).Code).
				To(Equal(http.StatusServiceUnavailable))
		})
	}
})
