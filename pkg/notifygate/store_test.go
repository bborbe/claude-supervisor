// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

// storeFixture is every slice-(b) case captured from `scripts/notify-gate.py` before any
// change, one list per function. `testdata/store.json` is its output, not a hand-written
// expectation.
type storeFixture struct {
	StoreItems []struct {
		Label  string          `json:"label"`
		Status int             `json:"status"`
		Body   string          `json:"body"`
		Out    json.RawMessage `json:"out"`
	} `json:"store_items"`
	StampItem []struct {
		Label  string  `json:"label"`
		Status int     `json:"status"`
		Out    *string `json:"out"`
	} `json:"stamp_item"`
	StampRequest [][]string `json:"stamp_request"`
	GateCandidates []struct {
		Label string          `json:"label"`
		Gate  notifygate.Gate `json:"gate"`
		Out   []string        `json:"out"`
	} `json:"gate_candidates"`
	GateItem []struct {
		Label string          `json:"label"`
		Gate  notifygate.Gate `json:"gate"`
		Out   *string         `json:"out"`
	} `json:"gate_item"`
	StoreStampOf []struct {
		Label string         `json:"label"`
		Item  map[string]any `json:"item"`
		Me    string         `json:"me"`
		Out   *notifygate.Stamp `json:"out"`
	} `json:"store_stamp_of"`
	EscalatingSessionID []struct {
		Label   string  `json:"label"`
		Environ *string `json:"environ"`
		Out     string  `json:"out"`
	} `json:"escalating_session_id"`
}

var storeCaptured storeFixture

func init() {
	data, err := os.ReadFile("testdata/store.json")
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(data, &storeCaptured); err != nil {
		panic(err)
	}
}

// serve answers every request with one fixed status and body, so each captured case can be
// replayed against the Go client.
func serve(t ginkgo.GinkgoTInterface, status int, body string) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

var _ = ginkgo.Describe("the store join of notify-gate", func() {
	ctx := context.Background()

	ginkgo.It("reads the store the way the Python did", func() {
		gomega.Expect(storeCaptured.StoreItems).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.StoreItems {
			server := serve(ginkgo.GinkgoT(), entry.Status, entry.Body)
			items, err := notifygate.StoreItems(ctx, server.URL, 3*time.Second)
			if string(entry.Out) == "null" {
				// The Python's None: unreachable, unparseable, or a non-list/non-envelope body.
				gomega.Expect(err).NotTo(gomega.BeNil(), "store_items(%s) must fail", entry.Label)
				continue
			}
			gomega.Expect(err).To(gomega.BeNil(), "store_items(%s)", entry.Label)
			// Compared as decoded values, not bytes: the fixture is pretty-printed and the
			// question is which items were returned, not how they were formatted.
			var want any
			gomega.Expect(json.Unmarshal(entry.Out, &want)).To(gomega.Succeed())
			raw, marshalErr := json.Marshal(items)
			gomega.Expect(marshalErr).To(gomega.BeNil())
			var got any
			gomega.Expect(json.Unmarshal(raw, &got)).To(gomega.Succeed())
			gomega.Expect(got).To(gomega.Equal(want), "store_items(%s)", entry.Label)
		}
	})

	ginkgo.It("stamps the store the way the Python did", func() {
		gomega.Expect(storeCaptured.StampItem).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.StampItem {
			server := serve(ginkgo.GinkgoT(), entry.Status, "{}")
			// A status of 0 is the capture's sentinel for the no-item-id arm, which never
			// reaches the store at all.
			itemID := "item-1"
			if entry.Status == 0 {
				itemID = ""
			}
			reason := notifygate.StampItem(ctx, server.URL, itemID, "sess-1", 3*time.Second)
			want := ""
			if entry.Out != nil {
				want = *entry.Out
			}
			gomega.Expect(reason).To(gomega.Equal(want), "stamp_item(%s)", entry.Label)
		}
	})

	ginkgo.It("posts the stamp to the item's escalate endpoint", func() {
		// Asserted against the CAPTURED request, not a hand-written expectation: the path and
		// the body are the store's contract, and the Python's own POST is the source.
		gomega.Expect(storeCaptured.StampRequest).To(gomega.HaveLen(1))
		captured := storeCaptured.StampRequest[0]
		gomega.Expect(captured).To(gomega.HaveLen(3))
		wantMethod, wantPath, wantBody := captured[0], captured[1], captured[2]

		var method string
		var path string
		var body string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method = r.Method
			path = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		gomega.Expect(notifygate.StampItem(ctx, server.URL, "item-1", "sess-1", 3*time.Second)).To(gomega.BeEmpty())
		gomega.Expect(method).To(gomega.Equal(wantMethod))
		gomega.Expect(path).To(gomega.Equal(wantPath))
		// Python's `json.dumps` puts a space after the colon; Go's `json.Marshal` does not.
		// The body is decoded and compared, so the difference is named rather than hidden.
		gomega.Expect(strings.ReplaceAll(body, `":"`, `": "`)).To(gomega.Equal(wantBody))
	})

	ginkgo.It("resolves a gate's candidate items the way the Python did", func() {
		gomega.Expect(storeCaptured.GateCandidates).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.GateCandidates {
			candidates := notifygate.GateCandidates(entry.Gate, fixtureItems())
			ids := make([]string, 0, len(candidates))
			for _, item := range candidates {
				ids = append(ids, item.String("item_id"))
			}
			gomega.Expect(ids).To(gomega.Equal(entry.Out), "gate_candidates(%s)", entry.Label)
		}
	})

	ginkgo.It("resolves a gate's item the way the Python did", func() {
		gomega.Expect(storeCaptured.GateItem).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.GateItem {
			item := notifygate.GateItem(entry.Gate, fixtureItems())
			got := ""
			if item != nil {
				got = item.String("item_id")
			}
			want := ""
			if entry.Out != nil {
				want = *entry.Out
			}
			gomega.Expect(got).To(gomega.Equal(want), "gate_item(%s)", entry.Label)
		}
	})

	ginkgo.It("decides what suppresses a gate the way the Python did", func() {
		gomega.Expect(storeCaptured.StoreStampOf).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.StoreStampOf {
			stamp := notifygate.StoreStampOf(notifygate.Item(entry.Item), entry.Me)
			gomega.Expect(stamp).To(gomega.Equal(entry.Out), "store_stamp_of(%s)", entry.Label)
		}
	})

	ginkgo.It("reads the escalating identity the way the Python did", func() {
		gomega.Expect(storeCaptured.EscalatingSessionID).NotTo(gomega.BeEmpty())
		for _, entry := range storeCaptured.EscalatingSessionID {
			environ := map[string]string{}
			if entry.Environ != nil {
				environ["CLAUDE_CODE_SESSION_ID"] = *entry.Environ
			}
			gomega.Expect(notifygate.EscalatingSessionID(environ)).
				To(gomega.Equal(entry.Out), "escalating_session_id(%s)", entry.Label)
		}
	})

	ginkgo.It("keeps an ambiguous gate unresolved rather than picking one", func() {
		// The control for GateItem's tiebreak: three items for one session and a text that
		// matches none must stay nil. A first-or-all fallback would answer here and lose the
		// cross-layer de-dup without saying so.
		items := fixtureItems()
		gate := notifygate.Gate{Owner: "o", Text: "nothing like it", Session: "s1"}
		gomega.Expect(notifygate.GateCandidates(gate, items)).To(gomega.HaveLen(3))
		gomega.Expect(notifygate.GateItem(gate, items)).To(gomega.BeNil())
	})

	ginkgo.It("treats its own stamp as this session's to raise", func() {
		// The mirror-image bug: an own stamp read as a suppression deadlocks the manager
		// against itself on every later sweep.
		gomega.Expect(notifygate.StoreStampOf(
			notifygate.Item{"item_id": "a", "escalated_by": "me"}, "me")).To(gomega.BeNil())
	})
})

// fixtureItems mirrors the item set the capture ran over.
func fixtureItems() []notifygate.Item {
	return []notifygate.Item{
		{"item_id": "a", "producer_id": "s1", "payload": "first gate"},
		{"item_id": "b", "producer_id": "s1", "payload": "second gate"},
		{"item_id": "c", "producer_id": "s2", "payload": "third gate"},
		{"item_id": "d", "producer_id": "s1", "payload": "  spaced   text  "},
	}
}
