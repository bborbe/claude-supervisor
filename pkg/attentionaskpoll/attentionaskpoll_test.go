// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpoll_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
)

const testItemID = "0123456789abcdef0123456789abcdef"

// pollFixtureCase is one row of testdata/attentionask/fixtures.json.
type pollFixtureCase struct {
	Name   string                    `json:"name"`
	Argv   []string                  `json:"argv"`
	Items  map[string]map[string]any `json:"items"`
	Stdout string                    `json:"stdout"`
	Stderr string                    `json:"stderr"`
	Exit   int                       `json:"exit"`
}

// newStore starts a fixture attention store serving items, plus an optional board route.
func newStore(items map[string]map[string]any, board func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/1.0/attention/board" && board != nil {
			board(w, r)
			return
		}
		prefix := "/api/1.0/attention/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		item, ok := items[strings.TrimPrefix(r.URL.Path, prefix)]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no such item"})
			return
		}
		_ = json.NewEncoder(w).Encode(item)
	}))
}

func runPoll(cfg attentionaskpoll.Config, argv ...string) (string, string, int) {
	var stdout, stderr bytes.Buffer
	code := attentionaskpoll.Run(context.Background(), cfg, argv, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

var _ = Describe("attention-ask poll", func() {
	It("replays every captured Python case byte-identically with python3 absent from PATH", func() {
		GinkgoT().Setenv("PATH", "")
		body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "attentionask", "fixtures.json"))
		Expect(err).NotTo(HaveOccurred())
		var cases []pollFixtureCase
		Expect(json.Unmarshal(body, &cases)).To(Succeed())
		Expect(cases).To(HaveLen(8))
		for _, test := range cases {
			server := newStore(test.Items, nil)
			cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
			stdout, stderr, code := runPoll(cfg, test.Argv[1:]...)
			server.Close()
			Expect(code).To(Equal(test.Exit), "case %q: exit code", test.Name)
			Expect(stdout).To(Equal(test.Stdout), "case %q: stdout", test.Name)
			Expect(stderr).To(Equal(test.Stderr), "case %q: stderr", test.Name)
		}
	})

	It("refuses a non-store id without contacting the store", func() {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			http.NotFound(w, r)
		}))
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, "abc123")
		Expect(code).To(Equal(2))
		Expect(stdout).To(ContainSubstring("REFUSED: 'abc123' is not a store item id"))
		Expect(requests).To(Equal(0))
	})

	It("prints CARD_TARGET with --target for an open operator card", func() {
		items := map[string]map[string]any{testItemID: {"item_id": testItemID, "state": "open", "payload": "p"}}
		server := newStore(items, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID, "--target")
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\nCARD_TARGET: operator\n"))
	})

	It("prints ANSWERED for a HELD card and OPEN for a reopened one", func() {
		// A HELD card (state open + answered_at, not marked failed_returned) is the
		// operator's live answer awaiting delivery — poll must print ANSWERED.
		held := map[string]map[string]any{testItemID: {
			"item_id": testItemID, "state": "open", "payload": "p",
			"answered_at": "2026-12-17T18:43:11Z", "answered_by": "operator",
			"answered_client": map[string]any{"user_agent": "Mozilla/5.0", "remote_addr": "127.0.0.1:1", "automation": false},
			"answer":          map[string]any{"kind": "option", "value": "run it"},
		}}
		server := newStore(held, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(ContainSubstring("ANSWERED: option: run it"))
		Expect(stdout).NotTo(ContainSubstring("OPEN\n"))

		// A card reopened after a failed delivery is a live gate again: OPEN.
		reopened := map[string]map[string]any{testItemID: {
			"item_id": testItemID, "state": "open", "payload": "p",
			"answer_delivery": "failed_returned", "answered_at": "2026-12-17T18:43:11Z", "answered_by": "operator",
		}}
		rserver := newStore(reopened, nil)
		defer rserver.Close()
		rcfg := attentionaskpoll.Config{StoreURL: rserver.URL, Timeout: 5 * time.Second, Client: rserver.Client()}
		stdout, _, code = runPoll(rcfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\n"))
	})

	It("prints ON_BOARD: no only when the board read succeeded and omits the card", func() {
		items := map[string]map[string]any{testItemID: {"item_id": testItemID, "state": "open", "payload": "p"}}
		emptyBoard := func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode([]any{}) }
		server := newStore(items, emptyBoard)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\nON_BOARD: no\n"))

		listed := newStore(items, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"item_id": testItemID}})
		})
		defer listed.Close()
		cfg = attentionaskpoll.Config{StoreURL: listed.URL, Timeout: 5 * time.Second, Client: listed.Client()}
		stdout, _, code = runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\n"))

		// A goal:/topic: card is withheld by design; ON_BOARD: no must not fire on it.
		goalItems := map[string]map[string]any{testItemID: {
			"item_id": testItemID, "state": "open", "payload": "p", "target": "goal:g",
		}}
		goalServer := newStore(goalItems, emptyBoard)
		defer goalServer.Close()
		cfg = attentionaskpoll.Config{StoreURL: goalServer.URL, Timeout: 5 * time.Second, Client: goalServer.Client()}
		stdout, _, code = runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\n"))
	})

	It("omits ON_BOARD: no when the board route is unreadable (404)", func() {
		items := map[string]map[string]any{testItemID: {"item_id": testItemID, "state": "open", "payload": "p"}}
		server := newStore(items, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("OPEN\n"))
	})

	It("prints DECLINED and HIDDEN terminals", func() {
		base := map[string]any{
			"item_id": testItemID, "state": "answered", "answered_at": "2026-12-12T10:00:00Z",
			"answered_by": "operator", "answered_client": map[string]any{"user_agent": "Mozilla/5.0"},
		}
		declined := map[string]any{}
		hidden := map[string]any{}
		for key, value := range base {
			declined[key] = value
			hidden[key] = value
		}
		declined["answer"] = map[string]any{"kind": "skip"}
		hidden["answer"] = map[string]any{"kind": "hidden"}
		items := map[string]map[string]any{
			testItemID: declined,
		}
		server := newStore(items, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("DECLINED: skip\nANSWERED_BY: operator\nANSWERED_CLIENT: Mozilla/5.0\n"))

		hiddenServer := newStore(map[string]map[string]any{testItemID: hidden}, nil)
		defer hiddenServer.Close()
		cfg = attentionaskpoll.Config{StoreURL: hiddenServer.URL, Timeout: 5 * time.Second, Client: hiddenServer.Client()}
		stdout, _, code = runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("HIDDEN\nANSWERED_BY: operator\nANSWERED_CLIENT: Mozilla/5.0\n"))
	})

	It("renders a permission decision and multi-question answers", func() {
		permission := map[string]any{
			"item_id": testItemID, "state": "answered", "answered_at": "2026-12-12T10:00:00Z",
			"answered_by": "attention-answer", "decision": "allow",
			"answered_client": map[string]any{"user_agent": "curl/8"},
		}
		server := newStore(map[string]map[string]any{testItemID: permission}, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal("ANSWERED: decision: allow\nANSWERED_BY: attention-answer\nANSWERED_CLIENT: curl/8\n"))

		multi := map[string]any{
			"item_id": testItemID, "state": "answered", "answered_at": "2026-12-12T10:00:00Z",
			"answered_by": "operator",
			"answered_client": map[string]any{
				"user_agent": "Mozilla/5.0", "remote_addr": "10.0.0.1", "forwarded_for": "203.0.113.9",
			},
			"answers": []any{
				map[string]any{"question": "Q1", "kind": "option", "value": "1"},
				map[string]any{"question": "Q2", "kind": "text", "value": "hello"},
			},
		}
		multiServer := newStore(map[string]map[string]any{testItemID: multi}, nil)
		defer multiServer.Close()
		cfg = attentionaskpoll.Config{StoreURL: multiServer.URL, Timeout: 5 * time.Second, Client: multiServer.Client()}
		stdout, _, code = runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal(
			"ANSWERED: Q1: option: 1; Q2: text: hello\n" +
				"ANSWERED_BY: operator\n" +
				"ANSWERED_CLIENT: Mozilla/5.0 @ 10.0.0.1 (forwarded_for: 203.0.113.9)\n"))
	})

	It("names a timeout as a timeout, never as unreachable", func() {
		block := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-block
		}))
		defer func() {
			close(block)
			server.Close()
		}()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 20 * time.Millisecond}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(1))
		Expect(stdout).To(Equal(
			"FAILED: attention store at " + server.URL +
				" did not answer within 0.02s (timed out — which is NOT proof the store is unreachable).\n"))
	})

	It("reports a refused connection as unreachable", func() {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		address := listener.Addr().String()
		Expect(listener.Close()).To(Succeed())
		cfg := attentionaskpoll.Config{StoreURL: "http://" + address, Timeout: 2 * time.Second}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(1))
		Expect(stdout).To(ContainSubstring("FAILED: attention store unreachable at http://" + address + " ("))
	})

	It("reports a non-404 HTTP error with the store's body", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		}))
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		stdout, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(1))
		Expect(stdout).To(Equal("FAILED: store returned 500 for " + testItemID + " -- boom\n"))
	})

	It("refuses a missing item id or an unknown flag with exit 2", func() {
		cfg := attentionaskpoll.Config{StoreURL: "http://127.0.0.1:1", Timeout: time.Second}
		stdout, stderr, code := runPoll(cfg)
		Expect(code).To(Equal(2))
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(ContainSubstring("item_id"))
		_, stderr, code = runPoll(cfg, testItemID, "--bogus")
		Expect(code).To(Equal(2))
		Expect(stderr).To(ContainSubstring("--bogus"))
	})

	It("reads the store URL, timeout and token from the environment", func() {
		cfg := attentionaskpoll.ConfigFromEnvWith(func(key string) string {
			switch key {
			case "ATTENTION_STORE_URL":
				return "http://127.0.0.1:19090/"
			case "ATTENTION_STORE_TIMEOUT":
				return "2.5"
			case "ATTENTION_STORE_TOKEN":
				return " secret "
			}
			return ""
		})
		Expect(cfg.StoreURL).To(Equal("http://127.0.0.1:19090"))
		Expect(cfg.Timeout).To(Equal(2500 * time.Millisecond))
		Expect(cfg.Token).To(Equal("secret"))
	})

	It("sends the bearer token on the store request", func() {
		seen := make(chan string, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1.0/attention/board" {
				http.NotFound(w, r)
				return
			}
			seen <- r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{"item_id": testItemID, "state": "open"})
		}))
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Token: "tok", Client: server.Client()}
		_, _, code := runPoll(cfg, testItemID)
		Expect(code).To(Equal(0))
		Expect(<-seen).To(Equal("Bearer tok"))
	})
})

var _ = Describe("attention-ask fetch", func() {
	It("returns the item the store holds", func() {
		server := newStore(map[string]map[string]any{testItemID: {"state": "open"}}, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		item, found, err := attentionaskpoll.Fetch(context.Background(), cfg, testItemID)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(item).To(HaveKeyWithValue("state", "open"))
	})

	It("reports a missing item as not found, not an error", func() {
		server := newStore(map[string]map[string]any{}, nil)
		defer server.Close()
		cfg := attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second, Client: server.Client()}
		_, found, err := attentionaskpoll.Fetch(context.Background(), cfg, testItemID)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("refuses an id that is not a store item id", func() {
		cfg := attentionaskpoll.Config{StoreURL: "http://127.0.0.1:1", Timeout: time.Second}
		_, found, err := attentionaskpoll.Fetch(context.Background(), cfg, "not-a-card-id")
		Expect(err).To(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("returns an error on a store failure and on an unparseable item", func() {
		status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer status.Close()
		cfg := attentionaskpoll.Config{StoreURL: status.URL, Timeout: 5 * time.Second, Client: status.Client()}
		_, found, err := attentionaskpoll.Fetch(context.Background(), cfg, testItemID)
		Expect(err).To(HaveOccurred())
		Expect(found).To(BeFalse())

		garbled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}))
		defer garbled.Close()
		cfg = attentionaskpoll.Config{StoreURL: garbled.URL, Timeout: 5 * time.Second, Client: garbled.Client()}
		_, found, err = attentionaskpoll.Fetch(context.Background(), cfg, testItemID)
		Expect(err).To(HaveOccurred())
		Expect(found).To(BeFalse())
	})
})
