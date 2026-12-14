// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type fakeFleetGoalSurface struct {
	report  pkg.FleetGoalReport
	err     error
	request pkg.FleetGoalRequest
}

func (f *fakeFleetGoalSurface) FleetSetGoalReport(
	_ context.Context,
	request pkg.FleetGoalRequest,
) (pkg.FleetGoalReport, error) {
	f.request = request
	return f.report, f.err
}

func fleetGoalRequest(method, host, body string) *http.Request {
	req := httptest.NewRequest(method, "/api/1.0/fleet-set-goal", strings.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	return req
}

var _ = Describe("FleetSetGoal handler", func() {
	It("returns 200 with the JSON report for a loopback POST", func() {
		surface := &fakeFleetGoalSurface{report: pkg.FleetGoalReport{
			Results: []pkg.FleetCommandResult{{SessionID: "s1", Outcome: pkg.FleetDelivered}},
		}}
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(surface).ServeHTTP(
			rec,
			fleetGoalRequest(http.MethodPost, "localhost",
				`{"sessions":{"s1":"the tests pass"}}`),
		)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var got pkg.FleetGoalReport
		Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
		Expect(got.Results).To(HaveLen(1))
		Expect(got.Results[0].Outcome).To(Equal(pkg.FleetDelivered))
		Expect(surface.request.Sessions).To(HaveKeyWithValue("s1", "the tests pass"))
	})

	It("passes the shared condition through", func() {
		surface := &fakeFleetGoalSurface{}
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(surface).ServeHTTP(
			rec,
			fleetGoalRequest(http.MethodPost, "localhost", `{"condition":"the tests pass"}`),
		)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(surface.request.Condition).To(Equal("the tests pass"))
	})

	It("returns 403 for a non-loopback caller", func() {
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(&fakeFleetGoalSurface{}).ServeHTTP(
			rec,
			fleetGoalRequest(http.MethodPost, "example.com", `{"condition":"x"}`),
		)
		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("returns 405 for a non-POST method", func() {
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(&fakeFleetGoalSurface{}).ServeHTTP(
			rec, fleetGoalRequest(http.MethodGet, "localhost", ""))
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("returns 415 for a non-JSON content-type", func() {
		req := httptest.NewRequest(
			http.MethodPost, "/api/1.0/fleet-set-goal", strings.NewReader(`{}`))
		req.Host = "localhost"
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(&fakeFleetGoalSurface{}).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
	})

	It("returns 400 for a malformed body", func() {
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(&fakeFleetGoalSurface{}).ServeHTTP(
			rec, fleetGoalRequest(http.MethodPost, "localhost", `{not json`))
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("returns 400 when the request shape is refused", func() {
		surface := &fakeFleetGoalSurface{err: pkg.ErrFleetGoalShape}
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(surface).ServeHTTP(
			rec, fleetGoalRequest(http.MethodPost, "localhost", `{"condition":"x","sessions":{"s1":"y"}}`))
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("returns 500 when the surface errors", func() {
		surface := &fakeFleetGoalSurface{err: errors.New("boom")}
		rec := httptest.NewRecorder()
		handler.FleetSetGoal(surface).ServeHTTP(
			rec, fleetGoalRequest(http.MethodPost, "localhost", `{"condition":"x"}`))
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})
})
