// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestAttentionAnswer(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "attention-answer suite")
}

// fixtureStore serves the two endpoints slice (a) reads, from an in-memory item list.
func fixtureStore(items []map[string]any, closeStatus int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
			_ = json.NewEncoder(w).Encode(items)
		case r.Method == http.MethodPost && len(r.URL.Path) > 10 &&
			r.URL.Path[len(r.URL.Path)-6:] == "/close":
			w.WriteHeader(closeStatus)
			_, _ = w.Write([]byte(`{"state":"closed"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND"}}`))
		}
	}))
}

var _ = ginkgo.Describe("attention-answer", func() {
	ginkgo.Describe("ResolveTarget", func() {
		registry := []RegistryEntry{
			{SessionID: "s1", Name: "claude-a"},
			{SessionID: "s2", Name: "claude-b"},
			{SessionID: "s3", Name: "claude-b"},
		}

		ginkgo.It("names the session that produced the item", func() {
			name, reason := ResolveTarget("s1", registry)
			gomega.Expect(name).To(gomega.Equal("claude-a"))
			gomega.Expect(reason).To(gomega.BeEmpty())
		})

		ginkgo.It("refuses an exited producer", func() {
			name, reason := ResolveTarget("gone", registry)
			gomega.Expect(name).To(gomega.BeEmpty())
			gomega.Expect(reason).To(gomega.Equal("session exited"))
		})

		ginkgo.It("refuses a name two live sessions share", func() {
			name, reason := ResolveTarget("s2", registry)
			gomega.Expect(name).To(gomega.BeEmpty())
			gomega.Expect(reason).To(gomega.Equal(`name ambiguous (2 sessions named "claude-b")`))
		})

		ginkgo.It("refuses a session with no name", func() {
			name, reason := ResolveTarget("s9", []RegistryEntry{{SessionID: "s9"}})
			gomega.Expect(name).To(gomega.BeEmpty())
			gomega.Expect(reason).To(gomega.Equal("session has no name"))
		})
	})

	ginkgo.It("renders the TARGET line, and the UNDELIVERABLE line with its reason", func() {
		registry := []RegistryEntry{{SessionID: "s1", Name: "claude-a"}}
		gomega.Expect(TargetLine("s1", registry)).To(gomega.Equal("TARGET: claude-a"))
		gomega.Expect(TargetLine("gone", registry)).To(gomega.Equal("UNDELIVERABLE: session exited"))
	})

	ginkgo.Describe("CmdNext", func() {
		ginkgo.It("lists open items oldest first with a per-mechanism route", func() {
			server := fixtureStore([]map[string]any{
				{"item_id": "b", "state": "open", "created_at": "2026-12-10T02:00:00Z",
					"payload": "  second\n  item ", "answer_mechanism": "permission",
					"interrupt_class": "pick", "producer_id": "s1"},
				{"item_id": "a", "state": "open", "created_at": "2026-12-10T01:00:00Z",
					"payload": "first item", "answer_mechanism": "message",
					"interrupt_class": "routine", "producer_id": "s1"},
				{"item_id": "c", "state": "closed", "created_at": "2026-12-10T00:00:00Z"},
			}, http.StatusOK)
			defer server.Close()
			cfg := Config{StoreURL: server.URL, Timeout: 3 * time.Second}
			var out bytes.Buffer
			code := CmdNext(context.Background(), cfg,
				[]RegistryEntry{{SessionID: "s1", Name: "claude-a"}}, &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(
				"1. [routine] a -- first item\n" +
					"   TARGET: claude-a\n" +
					"2. [pick] b -- second item\n" +
					"   answerable here with --decision allow|deny (delivered by supervisor poll)\n",
			))
		})

		ginkgo.It("says so when the store holds nothing open", func() {
			server := fixtureStore(nil, http.StatusOK)
			defer server.Close()
			var out bytes.Buffer
			code := CmdNext(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second}, nil, &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("No open items.\n"))
		})

		ginkgo.It("reports a store failure with the status and exit 1", func() {
			server := fixtureStore(nil, http.StatusInternalServerError)
			defer server.Close()
			// The list endpoint answers 200 here, so make the whole store 500 instead.
			broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer broken.Close()
			var out bytes.Buffer
			code := CmdNext(context.Background(),
				Config{StoreURL: broken.URL, Timeout: 3 * time.Second}, nil, &out)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("FAILED: store returned 500\n"))
		})
	})

	ginkgo.Describe("CmdDismiss", func() {
		ginkgo.It("closes the item and prints the dismissed line", func() {
			server := fixtureStore(nil, http.StatusOK)
			defer server.Close()
			var out bytes.Buffer
			code := CmdDismiss(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second}, "item-1", "arm", &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("DISMISSED: item-1\n"))
		})

		ginkgo.It("reports a second dismiss as a store failure, never a silent no-op", func() {
			server := fixtureStore(nil, http.StatusConflict)
			defer server.Close()
			var out bytes.Buffer
			code := CmdDismiss(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second}, "item-1", "arm", &out)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("FAILED: store returned 409\n"))
		})
	})
})
