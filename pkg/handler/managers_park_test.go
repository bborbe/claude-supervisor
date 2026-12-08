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
	"time"

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// parkEffects records every side effect a park could have. The park's own rules
// are covered in pkg/managerfleet; here it only proves the handler caused none it
// should not have.
type parkEffects struct {
	deferred int
	restored int
	closed   int
}

func (e *parkEffects) Defer(context.Context, managerfleet.Row, time.Time) error {
	e.deferred++
	return nil
}

func (e *parkEffects) Restore(context.Context, managerfleet.Row, string) error {
	e.restored++
	return nil
}

func (e *parkEffects) Read(context.Context, managerfleet.Row) (string, error) {
	return "", nil
}

func (e *parkEffects) Close(context.Context, string) (string, string, error) {
	e.closed++
	return "", "", nil
}

// newManagersParker builds a real parker over newManagersCensus's machine, whose
// one manager is WORKING — so a well-formed park answers a skip.
func newManagersParker() (*managerfleet.Parker, *parkEffects) {
	census, sessions := newManagersCensus()
	effects := &parkEffects{}
	return &managerfleet.Parker{
		Driver: &managerfleet.Driver{
			Census:   census,
			Registry: pkg.NewSessionRegistry(sessions),
			Pane:     &drivePane{},
			Now: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
				return libtime.DateTime(managersNow)
			}),
		},
		Defer:  effects,
		Closer: effects,
	}, effects
}

// serveManagersPark runs one request through the handler.
func serveManagersPark(method, body string, parker pkg.ManagerParker) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/managers/park", strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ManagersPark(parker).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("ManagersPark", func() {
	It("answers 405 for a method other than POST", func() {
		parker, effects := newManagersParker()

		rec := serveManagersPark(http.MethodGet, "", parker)

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("POST"))
		Expect(*effects).To(Equal(parkEffects{}))
	})

	DescribeTable("answers 400 with the error shape for a malformed body",
		func(body string) {
			parker, effects := newManagersParker()

			rec := serveManagersPark(http.MethodPost, body, parker)

			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			var decoded managersError
			Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
			Expect(decoded.Error.Code).To(Equal("Bad Request"))
			Expect(decoded.Error.Message).To(ContainSubstring("invalid manager request"))
			Expect(*effects).To(Equal(parkEffects{}))
		},
		Entry("not JSON", `nope`),
		Entry("no session id", `{}`),
		Entry("a wake more than seven days ahead",
			`{"session_id":"`+managersSession+`","wake":"2027-01-01T00:00:00Z"}`),
		Entry("a wake that is not RFC3339",
			`{"session_id":"`+managersSession+`","wake":"2099-01-01"}`),
	)

	// A skip is an answer, not a failure: 200, with the token saying why.
	It("answers 200 with the result for a well-formed request", func() {
		parker, effects := newManagersParker()

		rec := serveManagersPark(http.MethodPost, `{"session_id":"`+managersSession+`"}`, parker)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		key := managerfleet.StateKey(managerfleet.BucketWorking, []managerfleet.TaskFacts{
			{Name: "Build It", Status: "next", Phase: "planning"},
		})
		Expect(rec.Body.Bytes()).To(MatchJSON(`{
			"session_id": "` + managersSession + `",
			"subject": "Ship It",
			"kind": "goal",
			"bucket": "WORKING",
			"state_key": "` + key + `",
			"result": "skip:not-wait-bucket",
			"detail": "1 runnable task",
			"wake": "",
			"park_count": 0,
			"card_requested": false,
			"reopen_path": ""
		}`))
		Expect(*effects).To(Equal(parkEffects{}))
	})

	It("answers 500 when no parker is wired", func() {
		rec := serveManagersPark(http.MethodPost, `{"session_id":"s"}`, nil)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec.Body.String()).To(ContainSubstring("not wired"))
	})

	// One parker, two faces: the tool's text is the REST body.
	It("returns the same JSON as the manager_park tool", func() {
		parker, _ := newManagersParker()
		rest := serveManagersPark(http.MethodPost, `{"session_id":"`+managersSession+`"}`, parker)
		Expect(rest.Code).To(Equal(http.StatusOK))

		req := httptest.NewRequest(http.MethodPost, "/supervisor/mcp", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_park","arguments":{"session_id":"`+managersSession+`"}}}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		server := &pkg.RosterToolServer{Roster: openFakeRoster{}, Park: parker}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var reply openMCPResult
		Expect(json.Unmarshal(rec.Body.Bytes(), &reply)).To(Succeed())
		Expect(reply.Result.IsError).To(BeFalse())
		Expect(reply.Result.Content).To(HaveLen(1))
		Expect(reply.Result.Content[0].Text).To(Equal(rest.Body.String()))
	})
})
