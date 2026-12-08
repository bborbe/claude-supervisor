// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

type fakeFlaggedStatesSource struct {
	snapshot pkg.FlaggedStatesSnapshot
	ticked   bool
}

func (f fakeFlaggedStatesSource) FlaggedStates() (pkg.FlaggedStatesSnapshot, bool) {
	return f.snapshot, f.ticked
}

var _ = ginkgo.Describe("NewFlaggedStatesHandler", func() {
	serve := func(method, remote string, sources ...FlaggedStatesSource) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/1.0/flagged-states", nil)
		req.Host = "127.0.0.1:18090"
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		NewFlaggedStatesHandler(sources...).ServeHTTP(rec, req)
		return rec
	}
	const loopback = "127.0.0.1:12345"

	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		gomega.Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(gomega.Succeed())
		return body
	}

	ticked := func(family string, counts pkg.RowStateCounts, rows ...pkg.RowStateEntry) fakeFlaggedStatesSource {
		return fakeFlaggedStatesSource{ticked: true, snapshot: pkg.FlaggedStatesSnapshot{
			Family:   family,
			TickedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
			Counts:   counts,
			Total:    counts.Total(),
			Rows:     rows,
		}}
	}

	ginkgo.It("answers 503 no-tick-yet before any family has ticked, never an all-zero body", func() {
		rec := serve(http.MethodGet, loopback,
			fakeFlaggedStatesSource{snapshot: pkg.FlaggedStatesSnapshot{Family: "private-personal"}},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusServiceUnavailable))
		body := decode(rec)
		gomega.Expect(body).NotTo(gomega.HaveKey("families"))
		errBody, ok := body["error"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "error is an object")
		gomega.Expect(errBody["code"]).To(gomega.Equal("no-tick-yet"))
	})

	ginkgo.It("serves one entry per family with its own counts, never a merged total", func() {
		rec := serve(http.MethodGet, loopback,
			ticked("private-personal", pkg.RowStateCounts{Running: 3, Broken: 2},
				pkg.RowStateEntry{Kind: "task", Key: "private-personal/task/a", State: pkg.RowStateBroken, Reason: "progress-stalled"}),
			ticked("seibert-brogrammers", pkg.RowStateCounts{Waiting: 4}),
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "families is a list")
		gomega.Expect(families).To(gomega.HaveLen(2))

		first, ok := families[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(first["family"]).To(gomega.Equal("private-personal"))
		gomega.Expect(first["ticked"]).To(gomega.BeTrue())
		gomega.Expect(first["total"]).To(gomega.BeNumerically("==", 5))
		counts, ok := first["counts"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(counts["broken"]).To(gomega.BeNumerically("==", 2))
		rows, ok := first["rows"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		// `kind` is additive: one session can serve a task and a goal, so `key` alone
		// does not identify a row. `key` keeps its meaning for existing consumers.
		row, ok := rows[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(row["kind"]).To(gomega.Equal("task"))
		gomega.Expect(row["key"]).To(gomega.Equal("private-personal/task/a"))

		second, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(second["family"]).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(second["total"]).To(gomega.BeNumerically("==", 4))
	})

	ginkgo.It("names a family that has not ticked yet, without counts, beside one that has", func() {
		rec := serve(http.MethodGet, loopback,
			ticked("private-personal", pkg.RowStateCounts{Broken: 1}),
			fakeFlaggedStatesSource{snapshot: pkg.FlaggedStatesSnapshot{Family: "seibert-brogrammers"}},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		pending, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(pending["family"]).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(pending["ticked"]).To(gomega.BeFalse())
		gomega.Expect(pending["total"]).To(gomega.BeNumerically("==", 0))
	})

	ginkgo.It("refuses a non-loopback caller before reading anything", func() {
		// The guard (pkg.LoopbackRequest) reads the Host header, the bound local
		// address and Origin — not RemoteAddr — so the request is made non-loopback
		// through the input the guard actually checks.
		req := httptest.NewRequest(http.MethodGet, "/api/1.0/flagged-states", nil)
		req.Host = "wrapper.example.com:18090"
		rec := httptest.NewRecorder()
		NewFlaggedStatesHandler(ticked("private-personal", pkg.RowStateCounts{Broken: 1})).
			ServeHTTP(rec, req)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusForbidden))
		gomega.Expect(rec.Body.Len()).To(gomega.BeZero())
	})

	ginkgo.It("refuses a non-GET method", func() {
		rec := serve(http.MethodPost, loopback, ticked("private-personal", pkg.RowStateCounts{}))
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusMethodNotAllowed))
		gomega.Expect(rec.Header().Get("Allow")).To(gomega.Equal("GET"))
	})
})
