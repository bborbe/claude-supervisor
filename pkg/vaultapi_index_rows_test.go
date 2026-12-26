// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("compact index rows", func() {
	indexFields := []string{"id", "title", "status", "vault", "claude_session_id", "goals",
		"defer_date", "flag", "flag_set_by", "role", "mode", "running", "running_set", "path", "blocked_by"}

	cachedClient := func(baseURL string, cache *IndexRowCache) HTTPVaultAPIClient {
		return HTTPVaultAPIClient{
			BaseURL:        baseURL,
			readCache:      NewVaultReadCache(VaultReadCacheTTL, 8, nil),
			indexReadCache: cache,
		}
	}

	ginkgo.It("projects full rows onto the compact index shape", func() {
		full := []VaultAPIRow{{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1", Goals: []string{"[[Goal]]"}, DeferDate: "2026-12-26",
			Flag: true, FlagSetBy: "operator", Role: "agent", Mode: "headless",
			Running: true, RunningSet: true, Path: "25 Tasks/Task One.md",
			BlockedBy: []string{"[[Blocker]]"},
		}}
		got := IndexRowsFromVaultRows(full)
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0]).To(gomega.Equal(IndexRow{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1", Goals: []string{"[[Goal]]"}, DeferDate: "2026-12-26",
			Flag: true, FlagSetBy: "operator", Role: "agent", Mode: "headless",
			Running: true, RunningSet: true, Path: "25 Tasks/Task One.md",
			BlockedBy: []string{"[[Blocker]]"},
		}))
	})

	ginkgo.It("builds the task index from compact rows", func() {
		index := NewTaskIndexFromIndexRows([]IndexRow{{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1",
		}})
		ref, ok := index.Lookup("sess-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(ref.Title).To(gomega.Equal("Task One"))
		gomega.Expect(ref.Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(ref.ID).To(gomega.Equal("t1"))
	})

	ginkgo.It("does not answer a session id carried by two compact rows", func() {
		index := NewTaskIndexFromIndexRows([]IndexRow{
			{ID: "t1", Title: "Task One", Status: "in_progress", Vault: "v1", SessionID: "sess-1"},
			{ID: "t2", Title: "Task Two", Status: "in_progress", Vault: "v2", SessionID: "sess-1"},
		})
		_, ok := index.Lookup("sess-1")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("prefers the compact reader over the full-row projection", func() {
		fake := &compactIndexFake{
			fakeVaultAPI: fakeVaultAPI{all: map[string][]VaultAPIRow{
				"task": {{ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal"}},
			}},
		}
		source := VaultAPIFlaggedRowsSource{Client: fake}
		rows, _, err := source.allRowsAt(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fake.compactCalls).To(gomega.BeNumerically(">", 0))
		gomega.Expect(rows["task"]).To(gomega.HaveLen(1))
		gomega.Expect(rows["task"][0].Title).To(gomega.Equal("Task One"))
	})

	ginkgo.It("decodes the compact index over HTTP and reuses the cached list", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal","claude_session_id":"sess-1","goals":["[[Goal]]"],"defer_date":"2026-12-26","flag":true,"flag_set_by":"operator","role":"agent","mode":"headless","running":true,"running_set":true,"path":"25 Tasks/Task One.md","blocked_by":["[[Blocker]]"]}],"total":1}`))
		}))
		defer server.Close()
		client := cachedClient(server.URL, NewIndexRowCache(VaultReadCacheTTL, 8, nil))

		first, at, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveLen(1))
		gomega.Expect(first[0].Title).To(gomega.Equal("Task One"))
		gomega.Expect(first[0].SessionID).To(gomega.Equal("sess-1"))
		gomega.Expect(first[0].Goals).To(gomega.Equal([]string{"[[Goal]]"}))
		gomega.Expect(first[0].Path).To(gomega.Equal("25 Tasks/Task One.md"))
		gomega.Expect(first[0].BlockedBy).To(gomega.Equal([]string{"[[Blocker]]"}))
		gomega.Expect(at).NotTo(gomega.BeZero())

		second, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(1)), "a second read inside the TTL is served from the cache")
	})

	ginkgo.It("is uncached when the client carries no read cache", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}

		_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, err = client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(2)), "a zero-value client fetches every read")
	})

	ginkgo.It("falls back to the unfiltered compact list only when the projection is unsupported", func() {
		var mu sync.Mutex
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.RequestURI())
			mu.Unlock()
			if r.URL.RawQuery != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		client := cachedClient(server.URL, NewIndexRowCache(VaultReadCacheTTL, 8, nil))

		rows, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("Task One"))
		mu.Lock()
		gomega.Expect(paths).To(gomega.HaveLen(2), "projection refused, then the unfiltered list")
		mu.Unlock()

		_, _, err = client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		mu.Lock()
		gomega.Expect(paths).To(gomega.HaveLen(2), "the fallback answer is cached under the projection key")
		mu.Unlock()
	})

	ginkgo.It("returns an unknown-field refusal instead of falling back", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"unknown_field","field":"goals"}`))
		}))
		defer server.Close()
		client := cachedClient(server.URL, NewIndexRowCache(VaultReadCacheTTL, 8, nil))

		_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnknownField)).To(gomega.BeTrue())
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(1)), "no unfiltered fallback on an unknown field")
	})

	ginkgo.It("does not cache an error", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if hits.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		client := cachedClient(server.URL, NewIndexRowCache(VaultReadCacheTTL, 8, nil))

		_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).To(gomega.HaveOccurred())
		rows, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(2)))
	})

	ginkgo.It("expires an entry after the cache TTL", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
		cache := NewIndexRowCache(VaultReadCacheTTL, 8, func() time.Time { return now })
		client := cachedClient(server.URL, cache)

		_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		now = now.Add(VaultReadCacheTTL + time.Second)
		_, _, err = client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(2)))
	})

	ginkgo.It("collapses concurrent misses into one fetch and honours a waiter's cancellation", func() {
		var hits atomic.Int64
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			<-release
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		client := cachedClient(server.URL, NewIndexRowCache(VaultReadCacheTTL, 8, nil))

		leaderDone := make(chan error, 1)
		go func() {
			_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
			leaderDone <- err
		}()
		gomega.Eventually(func() int64 { return hits.Load() }, time.Second).Should(gomega.Equal(int64(1)))

		waiterCtx, cancel := context.WithCancel(context.Background())
		waiterDone := make(chan error, 1)
		go func() {
			_, _, err := client.ListIndexFieldsAt(waiterCtx, "task", indexFields)
			waiterDone <- err
		}()
		time.Sleep(50 * time.Millisecond)
		cancel()
		gomega.Expect(<-waiterDone).To(gomega.HaveOccurred())

		joinedDone := make(chan []IndexRow, 1)
		go func() {
			rows, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			joinedDone <- rows
		}()
		time.Sleep(50 * time.Millisecond)
		close(release)
		gomega.Expect(<-leaderDone).NotTo(gomega.HaveOccurred())
		gomega.Expect(<-joinedDone).To(gomega.HaveLen(1))
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(1)))
	})

	ginkgo.It("clears the compact cache on RefreshVaultReads", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal"}],"total":1}`))
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{
			BaseURL:        server.URL,
			readCache:      defaultVaultReadCache,
			indexReadCache: defaultVaultIndexReadCache,
		}

		_, _, err := client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		RefreshVaultReads()
		_, _, err = client.ListIndexFieldsAt(context.Background(), "task", indexFields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(2)))
	})

	ginkgo.It("bounds the compact cache by its entry cap and byte budget", func() {
		cache := NewIndexRowCache(VaultReadCacheTTL, 1, nil)
		cache.maxBytes = 10 * vaultReadCacheIndexRowBytes
		fetch := func(n int) func(context.Context) ([]IndexRow, error) {
			return func(context.Context) ([]IndexRow, error) {
				rows := make([]IndexRow, n)
				for i := range rows {
					rows[i] = IndexRow{ID: "t"}
				}
				return rows, nil
			}
		}
		_, _, err := cache.RowsAt(context.Background(), "a", fetch(1))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, err = cache.RowsAt(context.Background(), "b", fetch(1))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cache.mu.Lock()
		gomega.Expect(cache.entries).To(gomega.HaveLen(1), "the entry cap evicts the least recently used key")
		_, aPresent := cache.entries["a"]
		_, bPresent := cache.entries["b"]
		gomega.Expect(aPresent).To(gomega.BeFalse())
		gomega.Expect(bPresent).To(gomega.BeTrue())
		cache.mu.Unlock()

		_, _, err = cache.RowsAt(context.Background(), "huge", fetch(11))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cache.mu.Lock()
		_, hugePresent := cache.entries["huge"]
		gomega.Expect(hugePresent).To(gomega.BeFalse(), "a list larger than the whole budget is not cached")
		cache.mu.Unlock()
	})
})

var _ = ginkgo.Describe("LoadDueParkIndex compact read", func() {
	ginkgo.It("reads the task and goal lists through the compact reader when the client has one", func() {
		fake := &compactIndexFake{
			fakeVaultAPI: fakeVaultAPI{all: map[string][]VaultAPIRow{
				"task": {
					{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
					{Title: "Blocker A", Vault: "private-personal", Status: "in_progress"},
				},
				"goal": {{Title: "Some Goal", Vault: "private-personal", Status: "in_progress"}},
			}},
		}

		index, err := LoadDueParkIndex(context.Background(), fake)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fake.compactCalls).To(gomega.Equal(2), "task and goal both read compact")
		blockers, err := index.Blockers("Gated Row")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(blockers).To(gomega.Equal([]string{"Blocker A"}))
	})
})

// compactIndexFake is a VaultAPIClient whose compact index reader answers the
// unfiltered list read, so a test can prove allRowsAt prefers it.
type compactIndexFake struct {
	fakeVaultAPI
	compactCalls int
}

func (f *compactIndexFake) ListIndexFieldsAt(
	_ context.Context, kind string, _ []string,
) ([]IndexRow, time.Time, error) {
	f.compactCalls++
	return IndexRowsFromVaultRows(f.all[kind]), time.Now(), nil
}
