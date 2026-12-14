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
		params := make([]string, 0, 501)
		for i := 0; i <= 500; i++ {
			params = append(params, "session=s"+strconv.Itoa(i))
		}
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodGet, "/api/1.0/activity?"+strings.Join(params, "&"))
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 405 for a method the route does not serve", func() {
		// POST is a served method now (the body form), so the refusal case is a
		// method neither form uses.
		rec := serve(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, http.MethodPut, "/api/1.0/activity?session=s1")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("answers 503 when the activity collaborators are not wired", func() {
		rec := serve(handler.SessionExtras{}, http.MethodGet, "/api/1.0/activity?session=s1")
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("ActivityBatch POST", func() {
	post := func(extras handler.SessionExtras, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(
			http.MethodPost, "/api/1.0/activity", strings.NewReader(body),
		)
		req.Header.Set("Content-Type", "application/json")
		handler.ActivityBatch(extras).ServeHTTP(rec, req)
		return rec
	}

	decode := func(rec *httptest.ResponseRecorder) []struct {
		SessionID    string     `json:"session_id"`
		LastActivity *time.Time `json:"last_activity"`
	} {
		var decoded struct {
			Activities []struct {
				SessionID    string     `json:"session_id"`
				LastActivity *time.Time `json:"last_activity"`
			} `json:"activities"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
		return decoded.Activities
	}

	It("answers the ids carried in the body, in order", func() {
		mtime := time.Now().Add(time.Minute).Truncate(time.Second)
		rec := post(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{mtime: &mtime},
		}, `{"sessions":["s1","s2","s3"]}`)

		Expect(rec.Code).To(Equal(http.StatusOK))
		rows := decode(rec)
		Expect(rows).To(HaveLen(3))
		for i, id := range []string{"s1", "s2", "s3"} {
			Expect(rows[i].SessionID).To(Equal(id))
			Expect(rows[i].LastActivity).NotTo(BeNil())
		}
	})

	It("collapses a repeated id", func() {
		rec := post(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, `{"sessions":["s1","s1","s2"]}`)

		Expect(rec.Code).To(Equal(http.StatusOK))
		rows := decode(rec)
		Expect(rows).To(HaveLen(2))
		Expect(rows[0].SessionID).To(Equal("s1"))
	})

	It("accepts a set larger than the GET ceiling, because the body has no URL limit", func() {
		// 600 ids is above maxActivityBatchSessions (500) and was refused on the
		// GET route; the POST route exists precisely so a board's whole session
		// set travels in one request.
		ids := make([]string, 0, 600)
		for i := 0; i < 600; i++ {
			ids = append(ids, "s"+strconv.Itoa(i))
		}
		payload, err := json.Marshal(map[string][]string{"sessions": ids})
		Expect(err).NotTo(HaveOccurred())

		rec := post(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, string(payload))

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(decode(rec)).To(HaveLen(600))
	})

	It("refuses an empty id list", func() {
		rec := post(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, `{"sessions":[]}`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("refuses a malformed body", func() {
		rec := post(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}, `{"sessions":`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("still answers the GET form, so existing consumers keep working", func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/1.0/activity?session=s1", nil)
		handler.ActivityBatch(handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
		}).ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(decode(rec)).To(HaveLen(1))
	})
})
