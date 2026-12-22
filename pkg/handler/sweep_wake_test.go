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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

type sweepWakeError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// serveSweepWake runs one request through the handler over loopback.
func serveSweepWake(
	method, contentType, body string,
	cfg sweepgate.Config,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/sweep/wake", strings.NewReader(body))
	req.Host = "localhost"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	handler.SweepWake(cfg).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("SweepWake", func() {
	const jsonType = "application/json"

	It("answers 405 for a method other than POST", func() {
		rec := serveSweepWake(http.MethodGet, jsonType, "", sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("POST"))
	})

	It("answers 415 for a body that is not declared JSON", func() {
		rec := serveSweepWake(http.MethodPost, "text/plain", `{"subject":"S"}`, sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
	})

	It("answers 403 to a request that did not come over loopback", func() {
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/sweep/wake",
			strings.NewReader(`{"subject":"S"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", jsonType)
		req.Header.Set("Origin", "https://example.com")
		rec := httptest.NewRecorder()

		handler.SweepWake(sweepgate.Config{}).ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("answers 400 for a body that is not JSON", func() {
		rec := serveSweepWake(http.MethodPost, jsonType, `{`, sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		var body sweepWakeError
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Code).To(Equal("Bad Request"))
	})

	It("answers 400 when the subject is missing", func() {
		rec := serveSweepWake(http.MethodPost, jsonType, `{"subject":"  "}`, sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 400 for a subject that would traverse a path", func() {
		rec := serveSweepWake(http.MethodPost, jsonType,
			`{"subject":"../../etc/passwd"}`, sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	// A daemon with no wake configured must say so: an empty 200 would read to the
	// caller as a wake that returned nothing, which is a different fact.
	It("answers 503 when no wake is configured", func() {
		rec := serveSweepWake(http.MethodPost, jsonType, `{"subject":"S"}`, sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		var body sweepWakeError
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Message).To(ContainSubstring("no wake is configured"))
	})

	It("runs the wake for the subject and answers its line", func() {
		var gotSubject, gotVault string
		cfg := sweepgate.Config{
			Vault: "/vaults/private-personal",
			Wake: func(_ context.Context, subject, vault string) string {
				gotSubject = subject
				gotVault = vault
				return "WOKEN pane=55 prompt='/supervisor:goal-drive --interval 15m' session=d8f4586e live=yes\n"
			},
		}

		rec := serveSweepWake(http.MethodPost, jsonType,
			`{"subject":"My Goal","vault":"/other/vault"}`, cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var body struct {
			Line string `json:"line"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Line).To(Equal(
			"WOKEN pane=55 prompt='/supervisor:goal-drive --interval 15m' session=d8f4586e live=yes"))
		Expect(gotSubject).To(Equal("My Goal"))
		// The daemon's own vault wins over the caller's: the wake wiring is bound to it.
		Expect(gotVault).To(Equal("/vaults/private-personal"))
	})

	It("answers an empty line when the wake returned nothing", func() {
		cfg := sweepgate.Config{
			Vault: "/vaults/private-personal",
			Wake:  func(context.Context, string, string) string { return "" },
		}

		rec := serveSweepWake(http.MethodPost, jsonType, `{"subject":"My Goal"}`, cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var body struct {
			Line string `json:"line"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Line).To(BeEmpty())
	})
})
