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

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// managersSession is the one manager newManagersCensus registers.
const managersSession = "11111111-1111-4111-8111-111111111111"

// drivePane is a terminal that records what was typed. The drive's own rules are
// covered in pkg/managerfleet; here it only proves the handler typed nothing it
// should not have.
type drivePane struct {
	sent []string
}

func (p *drivePane) PaneFor(context.Context, int) (string, error) { return "42", nil }

func (p *drivePane) Text(context.Context, string) (string, error) { return "❯ \n", nil }

func (p *drivePane) Send(_ context.Context, _ string, line string) error {
	p.sent = append(p.sent, line)
	return nil
}

// newManagersDriver builds a real driver over newManagersCensus's machine, whose
// one manager is WORKING — so a well-formed drive answers a skip.
func newManagersDriver() (*managerfleet.Driver, *drivePane) {
	census, sessions := newManagersCensus()
	pane := &drivePane{}
	return &managerfleet.Driver{
		Census:   census,
		Registry: pkg.NewSessionRegistry(sessions),
		Pane:     pane,
		Now: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(managersNow)
		}),
	}, pane
}

// serveManagersDrive runs one request through the handler.
func serveManagersDrive(
	method, contentType, body string,
	driver pkg.ManagerDriver,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/managers/drive", strings.NewReader(body))
	req.Host = "localhost"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	handler.ManagersDrive(driver).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("ManagersDrive", func() {
	const jsonType = "application/json"

	It("answers 405 for a method other than POST", func() {
		driver, pane := newManagersDriver()

		rec := serveManagersDrive(http.MethodGet, jsonType, "", driver)

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("POST"))
		var body managersError
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Code).To(Equal("Method Not Allowed"))
		Expect(pane.sent).To(BeEmpty())
	})

	It("answers 415 for a body that is not declared JSON", func() {
		driver, _ := newManagersDriver()

		rec := serveManagersDrive(http.MethodPost, "text/plain",
			`{"session_id":"`+managersSession+`"}`, driver)

		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
	})

	It("answers 403 to a request that did not come over loopback", func() {
		driver, _ := newManagersDriver()
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/managers/drive",
			strings.NewReader(`{"session_id":"`+managersSession+`"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", jsonType)
		req.Header.Set("Origin", "https://example.com")
		rec := httptest.NewRecorder()

		handler.ManagersDrive(driver).ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	DescribeTable("answers 400 with the error shape for a malformed body",
		func(body string) {
			driver, pane := newManagersDriver()

			rec := serveManagersDrive(http.MethodPost, jsonType, body, driver)

			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			var decoded managersError
			Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
			Expect(decoded.Error.Code).To(Equal("Bad Request"))
			Expect(decoded.Error.Message).To(ContainSubstring("invalid manager request"))
			Expect(pane.sent).To(BeEmpty())
		},
		Entry("not JSON", `nope`),
		Entry("an empty body", ``),
		Entry("no session id", `{}`),
		Entry("a blank session id", `{"session_id":""}`),
	)

	// A skip is an answer, not a failure: 200, with the token saying why.
	It("answers 200 with the result for a well-formed request", func() {
		driver, pane := newManagersDriver()

		rec := serveManagersDrive(http.MethodPost, jsonType,
			`{"session_id":"`+managersSession+`"}`, driver)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal(jsonType))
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
			"detail": "1 runnable task"
		}`))
		Expect(pane.sent).To(BeEmpty())
	})

	It("answers 200 with a refusal for a session that is no manager", func() {
		driver, _ := newManagersDriver()

		rec := serveManagersDrive(http.MethodPost, jsonType, `{"session_id":"nobody"}`, driver)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"result":"refused:unknown-session"`))
	})

	It("answers 500 when no driver is wired", func() {
		rec := serveManagersDrive(http.MethodPost, jsonType, `{"session_id":"s"}`, nil)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec.Body.String()).To(ContainSubstring("not wired"))
	})

	// One driver, two faces: the tool's text is the REST body.
	It("returns the same JSON as the manager_drive tool", func() {
		driver, _ := newManagersDriver()
		rest := serveManagersDrive(http.MethodPost, jsonType,
			`{"session_id":"`+managersSession+`"}`, driver)
		Expect(rest.Code).To(Equal(http.StatusOK))

		req := httptest.NewRequest(http.MethodPost, "/supervisor/mcp", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_drive","arguments":{"session_id":"`+managersSession+`"}}}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", jsonType)
		server := &pkg.RosterToolServer{Roster: openFakeRoster{}, Drive: driver}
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
