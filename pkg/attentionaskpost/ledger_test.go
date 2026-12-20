// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("RecordAsked", func() {
	ginkgo.It("stamps one question under its dedup key", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		now := time.Unix(1800000000, 0)
		gomega.Expect(attentionaskpost.RecordAsked("p1", "dedup-1", "mgr-1", 900, now)).To(gomega.BeTrue())
		record := attentionaskpost.ReadCarrier("p1", attentionaskpost.AskedSuffix)
		gomega.Expect(record).NotTo(gomega.BeNil())
		questions := record["questions"].(map[string]any)
		q := questions["dedup-1"].(map[string]any)
		gomega.Expect(q["manager_session_id"]).To(gomega.Equal("mgr-1"))
		gomega.Expect(q["round_seconds"]).To(gomega.Equal(float64(900)))
		gomega.Expect(q["asked_at"]).To(gomega.Equal(1800000000.0))
	})
})

var _ = ginkgo.Describe("RecordPostedCloser", func() {
	ginkgo.It("writes the closer under both producer and session id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "sess-1")
		attentionaskpost.RecordPostedCloser("prod-1", "pick — a", "dedup-1", "item-1", time.Unix(1800000000, 0))
		for _, key := range []string{"prod-1", "sess-1"} {
			record := attentionaskpost.ReadCarrier(key, attentionaskpost.PostedSuffix)
			gomega.Expect(record).NotTo(gomega.BeNil(), key)
			gomega.Expect(record["closer"]).To(gomega.Equal("pick — a"))
			gomega.Expect(record["item_id"]).To(gomega.Equal("item-1"))
		}
		gomega.Expect(filepath.Join(dir, "prod-1.posted.json")).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("is a no-op for an empty closer", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		attentionaskpost.RecordPostedCloser("prod-1", "", "dedup-1", "", time.Now())
		entries, _ := os.ReadDir(dir)
		gomega.Expect(entries).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("FetchItem", func() {
	ginkgo.It("returns the decoded item and sends the bearer token", func() {
		var gotAuth, gotPath string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"abc","kind":"message"}`))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "tok")
		item, err := attentionaskpost.FetchItem(context.Background(), "abc")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(item["id"]).To(gomega.Equal("abc"))
		gomega.Expect(gotAuth).To(gomega.Equal("Bearer tok"))
		gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/attention/abc"))
	})

	ginkgo.It("errors on a non-2xx response", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("not found"))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		_, err := attentionaskpost.FetchItem(context.Background(), "abc")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("ledger parity fixtures", func() {
	ginkgo.It("replays every captured slice-4 case", func() {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "attentionaskpost", "ledger", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		}
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		byName := map[string]any{}
		for _, c := range cases {
			byName[c.Name] = c.Value
		}
		now := time.Unix(1800000000, 0)

		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "sess-1")

		gomega.Expect(attentionaskpost.RecordAsked("p1", "dedup-1", "mgr-1", 900, now)).To(gomega.BeTrue())
		asked := attentionaskpost.ReadCarrier("p1", attentionaskpost.AskedSuffix)
		roundtrip := byName["record-asked-roundtrip"].(map[string]any)
		gomega.Expect(roundtrip["written"]).To(gomega.Equal(true))
		gomega.Expect(asked).To(gomega.Equal(roundtrip["read"]))

		attentionaskpost.RecordPostedCloser("prod-1", "pick — a", "dedup-1", "item-1", now)
		closer := byName["record-posted-closer-both-keys"].(map[string]any)
		gomega.Expect(attentionaskpost.ReadCarrier("prod-1", attentionaskpost.PostedSuffix)).
			To(gomega.Equal(closer["producer"]))
		gomega.Expect(attentionaskpost.ReadCarrier("sess-1", attentionaskpost.PostedSuffix)).
			To(gomega.Equal(closer["session"]))

		emptyDir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", emptyDir)
		attentionaskpost.RecordPostedCloser("prod-2", "", "dedup-2", "", now)
		entries, readErr := os.ReadDir(emptyDir)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.BeEmpty())
		gomega.Expect(byName["record-posted-closer-empty-closer"].(map[string]any)["noop"]).To(gomega.Equal(true))
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)

		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:9")
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "1")
		_, fetchErr := attentionaskpost.FetchItem(context.Background(), "abc")
		gomega.Expect(fetchErr).To(gomega.HaveOccurred())
		gomega.Expect(byName["fetch-item-dead-store"].(map[string]any)["error"]).To(gomega.Equal("URLError"))
	})
})
