// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/handler"
)

var _ = Describe("ActivityBatch", func() {
	serve := func(extras handler.SessionExtras, method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, nil)
		handler.ActivityBatch(extras).ServeHTTP(rec, req)
		return rec
	}

	// body decodes the response into the shape a consumer reads.
	body := func(rec *httptest.ResponseRecorder) struct {
		Activities []struct {
			SessionID    string     `json:"session_id"`
			LastActivity *time.Time `json:"last_activity"`
		} `json:"activities"`
	} {
		var decoded struct {
			Activities []struct {
				SessionID    string     `json:"session_id"`
				LastActivity *time.Time `json:"last_activity"`
			} `json:"activities"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
		return decoded
	}

	It("answers every requested session in one request", func() {
		dir := GinkgoT().TempDir()
		regPath := filepath.Join(dir, "1.json")
		Expect(os.WriteFile(regPath, []byte("{}"), 0o600)).To(Succeed())

		mtime := time.Now().Add(time.Minute).Truncate(time.Second)
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{location: regPath},
			Transcripts: &fakeTranscripts{mtime: &mtime},
		}, http.MethodGet, "/api/1.0/activity?session=s1&session=s2&session=s3")

		Expect(rec.Code).To(Equal(http.StatusOK))
		decoded := body(rec)
		Expect(decoded.Activities).To(HaveLen(3))
		for i, id := range []string{"s1", "s2", "s3"} {
			Expect(decoded.Activities[i].SessionID).To(Equal(id))
			Expect(decoded.Activities[i].LastActivity).NotTo(BeNil())
			Expect(decoded.Activities[i].LastActivity.Equal(mtime)).To(BeTrue())
		}
	})

	It("collapses a repeated session id to one row", func() {
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodGet, "/api/1.0/activity?session=s1&session=s1&session=s2")

		Expect(rec.Code).To(Equal(http.StatusOK))
		decoded := body(rec)
		Expect(decoded.Activities).To(HaveLen(2))
		Expect(decoded.Activities[0].SessionID).To(Equal("s1"))
		Expect(decoded.Activities[1].SessionID).To(Equal("s2"))
	})

	It("answers a row with a null activity for a session nothing resolves", func() {
		// A batch answers for the whole set, so an unknown id is an absence in the
		// answer rather than a failure of it — the per-session route is the one
		// that 404s on this input.
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodGet, "/api/1.0/activity?session=unknown")

		Expect(rec.Code).To(Equal(http.StatusOK))
		decoded := body(rec)
		Expect(decoded.Activities).To(HaveLen(1))
		Expect(decoded.Activities[0].SessionID).To(Equal("unknown"))
		Expect(decoded.Activities[0].LastActivity).To(BeNil())
	})

	It("falls back to the child table cwd when the registry does not list the session", func() {
		mtime := time.Now().Truncate(time.Second)
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Supervisor:  &fakeChildTable{fakeSupervisor: &fakeSupervisor{}, cwd: "/tmp/work"},
			Transcripts: &fakeTranscripts{mtime: &mtime},
		}, http.MethodGet, "/api/1.0/activity?session=s1")

		Expect(rec.Code).To(Equal(http.StatusOK))
		decoded := body(rec)
		Expect(decoded.Activities).To(HaveLen(1))
		Expect(decoded.Activities[0].LastActivity).NotTo(BeNil())
	})

	It("refuses a request naming no session", func() {
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodGet, "/api/1.0/activity")
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("refuses a request past the batch ceiling rather than truncating it", func() {
		// Truncating would publish "no activity" for every id past the cut, which a
		// caller cannot tell from a real absence.
		var target strings.Builder
		target.WriteString("/api/1.0/activity?session=s0")
		for i := 1; i <= 500; i++ {
			target.WriteString("&session=s")
			target.WriteString(strconv.Itoa(i))
		}
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodGet, target.String())
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 405 for a non-GET method", func() {
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodPost, "/api/1.0/activity?session=s1")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("answers 503 when the activity collaborators are not wired", func() {
		rec := serve(handler.SessionExtras{}, http.MethodGet, "/api/1.0/activity?session=s1")
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})
