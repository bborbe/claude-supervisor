// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

type fakeOpenableSource struct {
	rows []pkg.OpenableEntry
}

func (f fakeOpenableSource) Openable(context.Context) ([]pkg.OpenableEntry, error) {
	return f.rows, nil
}

var _ = ginkgo.Describe("NewMultiOpenableHandler", func() {
	serve := func(sources ...OpenableSource) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/1.0/openable", nil)
		req.Host = "127.0.0.1:18090"
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		NewMultiOpenableHandler(sources...).ServeHTTP(rec, req)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		var body map[string]any
		gomega.Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(gomega.Succeed())
		return body
	}

	ginkgo.It("drops the rows another family's tick owns", func() {
		body := serve(
			fakeOpenableSource{rows: []pkg.OpenableEntry{
				{Vault: "private-personal", Name: "p", Decision: "open"},
				{Vault: "seibert-brogrammers", Name: "s", Reason: pkg.ReasonForeignVault},
			}},
			fakeOpenableSource{rows: []pkg.OpenableEntry{
				{Vault: "seibert-brogrammers", Name: "s", Decision: "held", Reason: "blocked"},
				{Vault: "private-personal", Name: "p", Reason: pkg.ReasonForeignVault},
			}},
		)
		rows, ok := body["rows"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "rows is a []any")
		gomega.Expect(rows).To(gomega.HaveLen(2))
		names := make([]string, 0, len(rows))
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "row is a map[string]any")
			gomega.Expect(row["reason"]).NotTo(gomega.Equal(pkg.ReasonForeignVault))
			name, ok := row["name"].(string)
			gomega.Expect(ok).To(gomega.BeTrue(), "name is a string")
			names = append(names, name)
		}
		gomega.Expect(names).To(gomega.ConsistOf("p", "s"))
	})
})
