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
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("CmdAnswer", func() {
	// itemStore serves one item by id, and records any answer POST.
	itemStore := func(item map[string]any) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/i1":
				_ = json.NewEncoder(w).Encode(item)
			case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/i1/answer":
				_, _ = w.Write([]byte(`{"answered_at":"2026-12-11T00:00:00Z","answered_by":"operator"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND"}}`))
			}
		}))
	}

	// mirrorDir writes one open event-log card for `i1`.
	mirrorDir := func(kind string) string {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.events.jsonl"),
			[]byte(`{"item_id":"i1","type":"open","kind":"`+kind+`","session_id":"sess-1"}`+"\n"),
			0o600)).To(gomega.Succeed())
		return dir
	}

	run := func(store string, stateDir string, registry []RegistryEntry, by, decision string) (int, string) {
		var out bytes.Buffer
		code := CmdAnswer(context.Background(),
			Config{
				StoreURL: store, Timeout: 3 * time.Second, StateDir: stateDir,
				Deliver: func(_ context.Context, _, _ string) (int, string) { return 0, "delivered" },
			},
			registry, "i1", by, "sess-runner", decision, "", "", &out)
		return code, out.String()
	}

	ginkgo.It("refuses an id that is neither a store item nor an open log card", func() {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer store.Close()
		code, out := run(store.URL, ginkgo.GinkgoT().TempDir(), nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.Equal(
			"FAILED: i1 is neither a store item nor an open event-log card\n"))
	})

	ginkgo.It("answers a mirror card with no store write, then names the target", func() {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer store.Close()
		registry := []RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}}
		code, out := run(store.URL, mirrorDir("question"), registry, "operator", "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.HavePrefix("ANSWERED: i1 (no store record)\n"))
		gomega.Expect(out).To(gomega.HaveSuffix("TARGET: claude-a\n"))
	})

	ginkgo.It("refuses to relay a verdict for a mirror permission card", func() {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer store.Close()
		code, out := run(store.URL, mirrorDir("permission"), nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal(
			"REFUSED: i1 is a permission card; a relay cannot release another session's parked gate\n"))
	})

	ginkgo.It("refuses a mirror record that is not a card", func() {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer store.Close()
		code, out := run(store.URL, mirrorDir("idle"), nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.Equal("FAILED: i1 is a idle record, not a card\n"))
	})

	ginkgo.It("withholds a mirror answer it cannot deliver, and writes no marker", func() {
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer store.Close()
		dir := mirrorDir("question")
		code, out := run(store.URL, dir, nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.Equal("UNDELIVERABLE: session exited\n"))
	})

	ginkgo.It("refuses a permission card with no verdict", func() {
		store := itemStore(map[string]any{"item_id": "i1", "answer_mechanism": "permission"})
		defer store.Close()
		code, out := run(store.URL, "", nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.ContainSubstring("needs --decision"))
	})

	ginkgo.It("records a permission verdict and reports the unconfirmed delivery", func() {
		gomega.Expect(os.Setenv("ATTENTION_DELIVERY_WAIT", "0.05")).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("ATTENTION_DELIVERY_WAIT") }()
		store := itemStore(map[string]any{"item_id": "i1", "answer_mechanism": "permission"})
		defer store.Close()
		code, out := run(store.URL, "", nil, "operator", "allow")
		gomega.Expect(code).To(gomega.Equal(ExitNotDelivered))
		gomega.Expect(out).To(gomega.ContainSubstring("RECORDED: i1 at 2026-12-11T00:00:00Z by operator"))
		gomega.Expect(out).To(gomega.ContainSubstring("DECISION: allow"))
		gomega.Expect(out).To(gomega.ContainSubstring("UNCONFIRMED"))
	})

	ginkgo.It("refuses a card class that asks nothing", func() {
		store := itemStore(map[string]any{"item_id": "i1", "answer_mechanism": "ack"})
		defer store.Close()
		code, out := run(store.URL, "", nil, "operator", "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal(
			"REFUSED: i1 is ack-class; it asks nothing, so there is nothing to route\n"))
	})

	ginkgo.It("refuses a reserved payload for a lower arm", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message", "payload": "merge PR 5"})
		defer store.Close()
		code, out := run(store.URL, "", nil, "goal-manager", "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal(
			"REFUSED: i1: operator-only action: the payload names `merge`\n"))
	})

	ginkgo.It("refuses a bare settle by a lower arm", func() {
		store := itemStore(map[string]any{"item_id": "i1", "answer_mechanism": "message"})
		defer store.Close()
		code, out := run(store.URL, "", nil, "goal-manager", "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.ContainSubstring("this arm gave no answer"))
		gomega.Expect(out).To(gomega.ContainSubstring("cannot tell from an answer that was lost"))
	})

	ginkgo.It("answers a message card and reports who resolved it", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message",
			"producer_id": "sess-1", "options": []map[string]string{{"label": "done"}}})
		defer store.Close()
		registry := []RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}}
		code, out := run(store.URL, ginkgo.GinkgoT().TempDir(), registry, "operator", "done")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("ANSWERED: i1 at 2026-12-11T00:00:00Z"))
		gomega.Expect(out).To(gomega.ContainSubstring("RESOLVED_BY: sess-runner"))
		gomega.Expect(out).To(gomega.ContainSubstring("DELIVERED: sess-1"))
		gomega.Expect(out).ToNot(gomega.ContainSubstring("TARGET:"))
	})

	ginkgo.It("delivers the chosen option to the producer session after recording the answer", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message",
			"producer_id": "sess-1", "options": []map[string]string{{"label": "done"}}})
		defer store.Close()
		var gotSession, gotText string
		var out bytes.Buffer
		code := CmdAnswer(context.Background(),
			Config{
				StoreURL: store.URL, Timeout: 3 * time.Second, StateDir: ginkgo.GinkgoT().TempDir(),
				Deliver: func(_ context.Context, sessionID, text string) (int, string) {
					gotSession, gotText = sessionID, text
					return 0, "delivered"
				},
			},
			[]RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}},
			"i1", "operator", "sess-runner", "done", "", "", &out)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(gotSession).To(gomega.Equal("sess-1"))
		gomega.Expect(gotText).To(gomega.Equal("Answer to your attention card i1: done"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("DELIVERED: sess-1"))
	})

	ginkgo.It("reports a failed delivery and exits non-zero", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message",
			"producer_id": "sess-1", "options": []map[string]string{{"label": "done"}}})
		defer store.Close()
		var out bytes.Buffer
		code := CmdAnswer(context.Background(),
			Config{
				StoreURL: store.URL, Timeout: 3 * time.Second, StateDir: ginkgo.GinkgoT().TempDir(),
				Deliver: func(_ context.Context, _, _ string) (int, string) {
					return 1, "REFUSED: session exited"
				},
			},
			[]RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}},
			"i1", "operator", "sess-runner", "done", "", "", &out)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"DELIVERY_FAILED: deliver-message exited 1: REFUSED: session exited"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"RETRY: claude-wrapper deliver-message --session-id 'sess-1' --text"))
	})

	ginkgo.It("shell-quotes the retry text so the printed command is safe to run", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message",
			"producer_id": "sess-1", "options": []map[string]string{{"label": "It's done"}}})
		defer store.Close()
		var out bytes.Buffer
		code := CmdAnswer(context.Background(),
			Config{
				StoreURL: store.URL, Timeout: 3 * time.Second, StateDir: ginkgo.GinkgoT().TempDir(),
				Deliver: func(_ context.Context, _, _ string) (int, string) { return 1, "REFUSED" },
			},
			[]RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}},
			"i1", "operator", "sess-runner", "It's done", "", "", &out)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"RETRY: claude-wrapper deliver-message --session-id 'sess-1' --text " +
				"'Answer to your attention card i1: It'\\''s done'"))
	})

	ginkgo.It("records an operator bare settle without attempting delivery", func() {
		store := itemStore(map[string]any{
			"item_id": "i1", "answer_mechanism": "message", "producer_id": "sess-1"})
		defer store.Close()
		var deliveredCalled bool
		var out bytes.Buffer
		code := CmdAnswer(context.Background(),
			Config{
				StoreURL: store.URL, Timeout: 3 * time.Second, StateDir: ginkgo.GinkgoT().TempDir(),
				Deliver: func(_ context.Context, _, _ string) (int, string) {
					deliveredCalled = true
					return 0, "delivered"
				},
			},
			[]RegistryEntry{{SessionID: "sess-1", Name: "claude-a"}},
			"i1", "operator", "sess-runner", "", "", "", &out)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(deliveredCalled).To(gomega.BeFalse())
		gomega.Expect(out.String()).ToNot(gomega.ContainSubstring("DELIVERY_FAILED"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("ANSWERED: i1"))
	})
})
