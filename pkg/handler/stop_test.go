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

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// stopEffects is every collaborator a stop has, recording each call.
type stopEffects struct {
	scripts int
	vault   int
	closed  []string
}

func (e *stopEffects) RunScript(context.Context, string, ...string) (pkg.ScriptResult, error) {
	e.scripts++
	return pkg.ScriptResult{Stdout: "stopped\tx"}, nil
}

func (e *stopEffects) RunScriptWithStdin(
	ctx context.Context, _ string, name string, args ...string,
) (pkg.ScriptResult, error) {
	return e.RunScript(ctx, name, args...)
}

func (e *stopEffects) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	e.vault++
	for _, arg := range args {
		if arg == "get" {
			return []byte("sid-live\n"), nil
		}
	}
	return nil, nil
}

func (e *stopEffects) Close(_ context.Context, sessionID string) (string, string, error) {
	e.closed = append(e.closed, sessionID)
	return "", "", nil
}

func serveStop(method, body string, stopper handler.PageStopper) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/stop", strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Stop(stopper).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Stop", func() {
	var (
		effects *stopEffects
		stopper *managerfleet.Stopper
	)

	BeforeEach(func() {
		effects = &stopEffects{}
		stopper = &managerfleet.Stopper{
			Driver:     &managerfleet.Driver{},
			Scripts:    effects,
			Python:     "python3",
			ScriptsDir: "/sup/scripts",
			VaultCLI:   effects,
			Closer:     effects,
		}
	})

	It("answers 200 with the stop result", func() {
		rec := serveStop(http.MethodPost, `{"vault":"v","kind":"task","name":"T"}`, stopper)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		var result map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &result)).To(Succeed())
		Expect(result).To(HaveKeyWithValue("result", "closed"))
		Expect(result).To(HaveKeyWithValue("session_id", "sid-live"))
		Expect(result).To(HaveKeyWithValue("vault", "v"))
		Expect(result).To(HaveKeyWithValue("kind", "task"))
		Expect(result).To(HaveKeyWithValue("name", "T"))
		Expect(result).To(HaveKey("detail"))
		Expect(result["steps"]).To(HaveLen(5))
		Expect(effects.closed).To(Equal([]string{"sid-live"}))
	})

	It("answers 400 for an unknown kind and runs nothing", func() {
		rec := serveStop(http.MethodPost, `{"vault":"v","kind":"theme","name":"T"}`, stopper)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(ContainSubstring("invalid stop request"))
		Expect(effects.scripts).To(Equal(0))
		Expect(effects.vault).To(Equal(0))
		Expect(effects.closed).To(BeEmpty())
	})

	It("answers 400 for a body that is not JSON", func() {
		rec := serveStop(http.MethodPost, `nope`, stopper)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 403 for a non-loopback caller and runs nothing", func() {
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/stop",
			strings.NewReader(`{"vault":"v","kind":"task","name":"T"}`))
		req.Host = "example.com"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.Stop(stopper).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusForbidden))
		Expect(effects.scripts).To(Equal(0))
		Expect(effects.vault).To(Equal(0))
	})

	It("answers 415 for a non-JSON content type and runs nothing", func() {
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/stop",
			strings.NewReader(`{"vault":"v","kind":"task","name":"T"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		handler.Stop(stopper).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(effects.scripts).To(Equal(0))
		Expect(effects.vault).To(Equal(0))
	})

	It("answers 405 for a GET", func() {
		rec := serveStop(http.MethodGet, ``, stopper)
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("answers 500 when nothing is wired", func() {
		rec := serveStop(http.MethodPost, `{"vault":"v","kind":"task","name":"T"}`, nil)
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})
})
