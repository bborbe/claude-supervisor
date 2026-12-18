// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

var _ = Describe("TaskIndexStatsHandler", func() {
	serve := func(h http.Handler) map[string]int64 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/task-index", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var body map[string]int64
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		return body
	}

	It("reports index hits, scan fallbacks and the rebuild counter", func() {
		holder := &pkg.TaskIndexHolder{}
		holder.RecordHit()
		holder.RecordFallback()
		body := serve(handler.TaskIndexStatsHandler(holder, func() int64 { return 7 }))
		Expect(body).To(Equal(map[string]int64{
			"index_hits":     1,
			"scan_fallbacks": 1,
			"rebuilds":       7,
		}))
	})

	It("reports zero rebuilds when no rebuild counter is wired", func() {
		body := serve(handler.TaskIndexStatsHandler(&pkg.TaskIndexHolder{}, nil))
		Expect(body["rebuilds"]).To(BeZero())
	})
})
