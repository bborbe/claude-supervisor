// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package paneclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

func TestPaneClient(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "paneclient suite")
}

var _ = Describe("PaneClient", func() {
	It("lists the panes the route returns", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodGet))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes"))
			_, _ = w.Write([]byte(`{"panes":[{"window_id":2,"pane_id":11,"title":"t","tty_name":"/dev/ttys008"}]}`))
		}))
		defer srv.Close()

		panes, err := paneclient.New(srv.URL).List(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(panes).To(HaveLen(1))
		Expect(panes[0].WindowID).To(Equal(2))
		Expect(panes[0].PaneID).To(Equal(11))
		Expect(panes[0].Title).To(Equal("t"))
		Expect(panes[0].TTYName).To(Equal("/dev/ttys008"))
	})

	It("returns an empty slice, not nil, when there are no panes", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"panes":[]}`))
		}))
		defer srv.Close()

		panes, err := paneclient.New(srv.URL).List(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(panes).NotTo(BeNil())
		Expect(panes).To(BeEmpty())
	})

	It("reports a failed listing as an error, never an empty fleet", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "mux wedged", http.StatusInternalServerError)
		}))
		defer srv.Close()

		panes, err := paneclient.New(srv.URL).List(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(panes).To(BeNil())
	})

	It("activates a pane", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodPost))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes/5/activate"))
			_, _ = w.Write([]byte(`{"status":"activated"}`))
		}))
		defer srv.Close()

		Expect(paneclient.New(srv.URL).Activate(context.Background(), 5)).To(Succeed())
	})

	It("kills a pane through the kill route", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodPost))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes/83/kill"))
			_, _ = w.Write([]byte(`{"status":"killed"}`))
		}))
		defer srv.Close()

		Expect(paneclient.New(srv.URL).Kill(context.Background(), 83)).To(Succeed())
	})

	It("maps a 404 kill to ErrPaneNotFound", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "pane 9 is not a live pane", http.StatusNotFound)
		}))
		defer srv.Close()

		err := paneclient.New(srv.URL).Kill(context.Background(), 9)
		Expect(err).To(HaveOccurred())
		Expect(err).To(MatchError(paneclient.ErrPaneNotFound))
	})

	It("reports a non-2xx kill as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "kill wezterm pane failed", http.StatusInternalServerError)
		}))
		defer srv.Close()

		Expect(paneclient.New(srv.URL).Kill(context.Background(), 9)).NotTo(Succeed())
	})

	It("reports a refused connection as ErrPaneTransportAbsent", func() {
		_, err := paneclient.New("http://127.0.0.1:1").List(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(err).To(MatchError(paneclient.ErrPaneTransportAbsent))
	})

	It("reports malformed listing JSON as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not json`))
		}))
		defer srv.Close()

		_, err := paneclient.New(srv.URL).List(context.Background())
		Expect(err).To(HaveOccurred())
	})

	It("reports malformed pane text JSON as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not json`))
		}))
		defer srv.Close()

		_, err := paneclient.New(srv.URL).ReadText(context.Background(), 1, false)
		Expect(err).To(HaveOccurred())
	})

	It("reports a deadline-exceeded request as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		_, err := paneclient.New(srv.URL).List(ctx)
		Expect(err).To(HaveOccurred())
	})

	It("maps a 500 killed-child read to ErrPaneReadTimeout", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "list wezterm panes failed: signal: killed", http.StatusInternalServerError)
		}))
		defer srv.Close()

		_, err := paneclient.New(srv.URL).List(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(err).To(MatchError(paneclient.ErrPaneReadTimeout))
	})

	It("maps a 404 activate to ErrPaneNotFound", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "pane 9 is not a live pane", http.StatusNotFound)
		}))
		defer srv.Close()

		err := paneclient.New(srv.URL).Activate(context.Background(), 9)
		Expect(err).To(HaveOccurred())
		Expect(err).To(MatchError(paneclient.ErrPaneNotFound))
	})

	It("reads pane text and forwards the escapes flag", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodGet))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes/5/text"))
			Expect(r.URL.Query().Get("escapes")).To(Equal("1"))
			_, _ = w.Write([]byte(`{"text":"hello"}`))
		}))
		defer srv.Close()

		text, err := paneclient.New(srv.URL).ReadText(context.Background(), 5, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("hello"))
	})

	It("reads pane text with a scrollback window", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodGet))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes/5/text"))
			Expect(r.URL.Query().Get("scrollback")).To(Equal("200"))
			_, _ = w.Write([]byte(`{"text":"hello"}`))
		}))
		defer srv.Close()

		text, err := paneclient.New(srv.URL).ReadTextScrollback(context.Background(), 5, 200)
		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal("hello"))
	})

	It("types text without submitting", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodPost))
			Expect(r.URL.Path).To(Equal("/api/1.0/panes/5/text"))
			var body struct {
				Text string `json:"text"`
			}
			Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
			Expect(body.Text).To(Equal("answer"))
			_, _ = w.Write([]byte(`{"status":"typed"}`))
		}))
		defer srv.Close()

		Expect(paneclient.New(srv.URL).TypeText(context.Background(), 5, "answer")).To(Succeed())
	})

	It("fails every call when the base URL is not an http(s) origin", func() {
		client := paneclient.New("ftp://example.com")
		_, err := client.List(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(client.Activate(context.Background(), 1)).NotTo(Succeed())
	})

	It("reads SUPERVISOR_WRAPPER_URL from the environment with a localhost default", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"panes":[]}`))
		}))
		defer srv.Close()

		client := paneclient.NewFromEnv(func(string) string { return srv.URL })
		Expect(client.BaseURL()).To(Equal(srv.URL))
		_, err := client.List(context.Background())
		Expect(err).NotTo(HaveOccurred())

		fallback := paneclient.NewFromEnv(func(string) string { return "" })
		Expect(fallback.BaseURL()).To(Equal(paneclient.DefaultBaseURL))
	})
})
