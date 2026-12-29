// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

var _ = Describe("typing turn route", func() {
	serve := func(turns pkg.TypingTurns) func(method string, path string, body string) *httptest.ResponseRecorder {
		srv := handler.Session(&fakeSupervisor{}, nil, pkg.NewSessionLocks(), handler.SessionExtras{TypingTurns: turns})
		return func(method string, path string, body string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(method, "/api/1.0/sessions/"+path, strings.NewReader(body)))
			return rec
		}
	}

	It("lends a turn once and takes it back", func() {
		request := serve(pkg.NewTypingTurns(&contractTab{}, pkg.NewSessionLocks()))
		path := contractTabID + "/typing-turn"
		taken := request(http.MethodPost, path, "")
		Expect(taken.Code).To(Equal(http.StatusOK))
		var turn struct {
			ID      string `json:"turn_id"`
			Seconds int    `json:"seconds"`
		}
		Expect(json.Unmarshal(taken.Body.Bytes(), &turn)).To(Succeed())
		Expect(turn.Seconds).To(Equal(15))
		Expect(request(http.MethodPost, path, `{"seconds":60}`).Code).To(Equal(http.StatusConflict))
		Expect(request(http.MethodDelete, path+"/"+turn.ID, "").Body.String()).To(MatchJSON(`{"returned":true}`))
		Expect(request(http.MethodDelete, path+"/"+turn.ID, "").Body.String()).To(MatchJSON(`{"returned":false}`))
		Expect(request(http.MethodPost, path, `{"seconds":60}`).Code).To(Equal(http.StatusOK))
	})

	DescribeTable("refuses",
		func(method string, path string, body string, status int) {
			request := serve(pkg.NewTypingTurns(&contractTab{}, pkg.NewSessionLocks()))
			Expect(request(method, path, body).Code).To(Equal(status))
		},
		Entry("a session that is no tab", http.MethodPost, contractUnknownID+"/typing-turn", "", http.StatusNotFound),
		Entry("a turn that is too long", http.MethodPost, contractTabID+"/typing-turn", `{"seconds":61}`, http.StatusBadRequest),
		Entry("a negative length", http.MethodPost, contractTabID+"/typing-turn", `{"seconds":-1}`, http.StatusBadRequest),
		Entry("a broken body", http.MethodPost, contractTabID+"/typing-turn", `{`, http.StatusBadRequest),
		Entry("a return without an id", http.MethodDelete, contractTabID+"/typing-turn", "", http.StatusMethodNotAllowed),
	)

	It("answers 503 where no tab sessions are served", func() {
		Expect(serve(nil)(http.MethodPost, contractTabID+"/typing-turn", "").Code).To(Equal(http.StatusServiceUnavailable))
	})
})
