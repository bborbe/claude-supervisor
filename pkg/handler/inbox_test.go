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

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

var _ = Describe("session inbox route", func() {
	var sup *fakeSupervisor

	BeforeEach(func() {
		sup = &fakeSupervisor{}
	})

	serve := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/1.0/sessions/abc/inbox", strings.NewReader(body))
		handler.Session(sup, &fakeSequencer{}, pkg.NewSessionLocks(), handler.SessionExtras{}).ServeHTTP(rec, req)
		return rec
	}

	It("records an item and answers 202 with the item and the deduplicated flag", func() {
		rec := serve(http.MethodPost, `{"text":"hello","expires_in_seconds":90}`)

		Expect(rec.Code).To(Equal(http.StatusAccepted))
		var decoded struct {
			Item         map[string]any `json:"item"`
			Deduplicated *bool          `json:"deduplicated"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
		Expect(decoded.Item).To(HaveKeyWithValue("id", "item-1"))
		Expect(decoded.Item).To(HaveKeyWithValue("kind", "message"))
		Expect(decoded.Item).To(HaveKeyWithValue("text", "hello"))
		Expect(decoded.Item).To(HaveKeyWithValue("state", "accepted"))
		Expect(decoded.Item).To(HaveKey("accepted_at"))
		Expect(decoded.Item).To(HaveKey("expires_at"))
		Expect(decoded.Deduplicated).NotTo(BeNil(), "the flag is always present, not omitted when false")
		Expect(*decoded.Deduplicated).To(BeFalse())
		Expect(sup.enqueuedIDs).To(Equal([]string{"abc"}))
		Expect(sup.enqueued).To(Equal([]pkg.InboxRequest{{Text: "hello", ExpiresIn: 90 * time.Second}}))
	})

	It("leaves the expiry to the supervisor's default when the body names none", func() {
		rec := serve(http.MethodPost, `{"text":"hello"}`)

		Expect(rec.Code).To(Equal(http.StatusAccepted))
		Expect(sup.enqueued).To(Equal([]pkg.InboxRequest{{Text: "hello"}}))
	})

	It("passes answer_id through to the inbox request", func() {
		rec := serve(http.MethodPost, `{"text":"attention answer","answer_id":"answer-1"}`)

		Expect(rec.Code).To(Equal(http.StatusAccepted))
		Expect(sup.enqueued).To(Equal([]pkg.InboxRequest{{
			Text:     "attention answer",
			AnswerID: "answer-1",
		}}))
	})

	It("reports a collapsed slash command as deduplicated", func() {
		sup.inboxDeduplicated = true

		rec := serve(http.MethodPost, `{"text":"/reload-plugins"}`)

		Expect(rec.Code).To(Equal(http.StatusAccepted))
		Expect(rec.Body.String()).To(ContainSubstring(`"deduplicated":true`))
	})

	It("lists an empty inbox as an empty array, not null", func() {
		rec := serve(http.MethodGet, "")

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(strings.TrimSpace(rec.Body.String())).To(Equal(`{"items":[]}`))
	})

	It("lists the retained items", func() {
		sup.inboxItems = []pkg.InboxItem{
			{ID: "a", Kind: pkg.SlashCommandInboxItemKind, Text: "/compact", State: pkg.RanInboxItemState},
			{ID: "b", Kind: pkg.MessageInboxItemKind, Text: "hi", State: pkg.AcceptedInboxItemState},
		}

		rec := serve(http.MethodGet, "")

		Expect(rec.Code).To(Equal(http.StatusOK))
		var decoded struct {
			Items []map[string]any `json:"items"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
		Expect(decoded.Items).To(HaveLen(2))
		Expect(decoded.Items[0]).To(HaveKeyWithValue("state", "ran"))
		Expect(decoded.Items[1]).To(HaveKeyWithValue("id", "b"))
	})

	It("answers 405 for any other method", func() {
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
			Expect(serve(method, "").Code).To(Equal(http.StatusMethodNotAllowed), method)
		}
		Expect(sup.enqueued).To(BeEmpty())
	})

	DescribeTable("answers 400 and records nothing",
		func(body string) {
			rec := serve(http.MethodPost, body)

			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			Expect(sup.enqueued).To(BeEmpty())
		},
		Entry("an empty text", `{"text":""}`),
		Entry("a whitespace-only text", `{"text":"  \n\t"}`),
		Entry("a missing text", `{}`),
		Entry("a body that is not JSON", `not json`),
		Entry("a negative expiry", `{"text":"hello","expires_in_seconds":-1}`),
		Entry("an expiry too large to be a duration", `{"text":"hello","expires_in_seconds":9223372036854775807}`),
	)

	It("answers 400 for a slash command the supervisor refuses as not allowlisted", func() {
		sup.inboxErr = errors.Wrapf(context.Background(), pkg.ErrSlashCommandNotAllowed, "command %q", "/exit")

		rec := serve(http.MethodPost, `{"text":"/exit"}`)

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 429 when the session's inbox is full", func() {
		sup.inboxErr = errors.Wrapf(context.Background(), pkg.ErrInboxFull, "inbox full")

		rec := serve(http.MethodPost, `{"text":"hello"}`)

		Expect(rec.Code).To(Equal(http.StatusTooManyRequests))
	})

	It("answers 404 for an unknown session on both methods", func() {
		sup.inboxErr = errors.Wrapf(context.Background(), pkg.ErrSessionNotFound, "unknown session")

		Expect(serve(http.MethodPost, `{"text":"hello"}`).Code).To(Equal(http.StatusNotFound))
		Expect(serve(http.MethodGet, "").Code).To(Equal(http.StatusNotFound))
	})

	It("answers 410 for an exited session", func() {
		sup.inboxErr = errors.Wrapf(context.Background(), pkg.ErrSessionExited, "session exited")

		Expect(serve(http.MethodPost, `{"text":"hello"}`).Code).To(Equal(http.StatusGone))
	})
})
