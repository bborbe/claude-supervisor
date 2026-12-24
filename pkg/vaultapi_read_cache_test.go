// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("VaultReadCache", func() {
	var (
		now    time.Time
		clock  func() time.Time
		cache  *VaultReadCache
		calls  int
		rows   []VaultAPIRow
		fetch  func(context.Context) ([]VaultAPIRow, error)
		result []VaultAPIRow
		err    error
	)

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		clock = func() time.Time { return now }
		cache = NewVaultReadCache(45*time.Second, 4, clock)
		calls = 0
		rows = []VaultAPIRow{{ID: "1", Title: "A Row"}}
		fetch = func(context.Context) ([]VaultAPIRow, error) {
			calls++
			return rows, nil
		}
	})

	ginkgo.It("serves the cached rows inside the ttl without fetching again", func() {
		result, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result).To(gomega.Equal(rows))
		gomega.Expect(calls).To(gomega.Equal(1))

		now = now.Add(44 * time.Second)
		result, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result).To(gomega.Equal(rows))
		gomega.Expect(calls).To(gomega.Equal(1))
	})

	ginkgo.It("refetches once the ttl has elapsed", func() {
		_, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		now = now.Add(45 * time.Second)
		rows = []VaultAPIRow{{ID: "2", Title: "B Row"}}
		result, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result).To(gomega.Equal(rows))
		gomega.Expect(calls).To(gomega.Equal(2))
	})

	ginkgo.It("never caches an error and retries on the next call", func() {
		boom := stderrors.New("vault-api down")
		failing := func(context.Context) ([]VaultAPIRow, error) {
			calls++
			return nil, boom
		}
		_, err = cache.Rows(context.Background(), "key", failing)
		gomega.Expect(err).To(gomega.MatchError(boom))
		gomega.Expect(calls).To(gomega.Equal(1))

		result, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result).To(gomega.Equal(rows))
		gomega.Expect(calls).To(gomega.Equal(2))
	})

	ginkgo.It("collapses concurrent misses for the same key to one fetch", func() {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		blocking := func(context.Context) ([]VaultAPIRow, error) {
			calls++
			once.Do(func() { close(started) })
			<-release
			return rows, nil
		}
		var wg sync.WaitGroup
		results := make([][]VaultAPIRow, 5)
		errs := make([]error, 5)
		for i := range 5 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i], errs[i] = cache.Rows(context.Background(), "key", blocking)
			}(i)
		}
		<-started
		time.Sleep(50 * time.Millisecond)
		close(release)
		wg.Wait()
		gomega.Expect(calls).To(gomega.Equal(1))
		for i := range 5 {
			gomega.Expect(errs[i]).NotTo(gomega.HaveOccurred())
			gomega.Expect(results[i]).To(gomega.Equal(rows))
		}
	})

	ginkgo.It("lets a waiter abandon a slow fetch when its own context ends", func() {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		blocking := func(context.Context) ([]VaultAPIRow, error) {
			calls++
			close(started)
			<-release
			return rows, nil
		}
		go func() {
			_, _ = cache.Rows(context.Background(), "key", blocking)
		}()
		<-started

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = cache.Rows(ctx, "key", blocking)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(1))
	})

	ginkgo.It("evicts the oldest entry when the cache is full", func() {
		keys := []string{"a", "b", "c", "d", "e"}
		for _, key := range keys {
			now = now.Add(time.Second)
			_, err = cache.Rows(context.Background(), key, fetch)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		gomega.Expect(calls).To(gomega.Equal(5))
		// "a" was the oldest and the cache holds four entries, so it is gone.
		_, err = cache.Rows(context.Background(), "a", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(6))
		// "e" is still inside the ttl.
		_, err = cache.Rows(context.Background(), "e", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(6))
	})

	ginkgo.It("evicts the least-recently-used entry when the row budget is exceeded", func() {
		cache.maxEntries = 8
		cache.maxBytes = 3 * vaultReadCacheRowBytes
		for _, key := range []string{"a", "b", "c"} {
			now = now.Add(time.Second)
			_, err = cache.Rows(context.Background(), key, fetch)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		// Touch "a" so "b" becomes the least-recently-used entry.
		now = now.Add(time.Second)
		_, err = cache.Rows(context.Background(), "a", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		now = now.Add(time.Second)
		_, err = cache.Rows(context.Background(), "d", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(4))

		_, err = cache.Rows(context.Background(), "a", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(4))
		_, err = cache.Rows(context.Background(), "c", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(4))
		_, err = cache.Rows(context.Background(), "b", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(5))
	})

	ginkgo.It("does not cache one row list larger than the byte budget", func() {
		cache.maxBytes = vaultReadCacheRowBytes / 2
		_, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = cache.Rows(context.Background(), "key", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls).To(gomega.Equal(2))
	})

	ginkgo.It("disables itself when the ttl is not positive", func() {
		gomega.Expect(NewVaultReadCache(0, 4, clock)).To(gomega.BeNil())
		gomega.Expect(NewVaultReadCache(-time.Second, 4, clock)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("HTTPVaultAPIClient read cache", func() {
	var (
		ctx    context.Context
		server *httptest.Server
		client HTTPVaultAPIClient
		now    time.Time
		mu     sync.Mutex
		paths  []string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		paths = nil
	})

	ginkgo.AfterEach(func() {
		if server != nil {
			server.Close()
			server = nil
		}
	})

	serve := func(handler http.HandlerFunc) {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
			mu.Unlock()
			handler(w, r)
		}))
		client = HTTPVaultAPIClient{
			BaseURL:        server.URL + "/api/v1",
			listAllCalls:   &atomic.Int64{},
			listVaultCalls: &atomic.Int64{},
			readCache:      NewVaultReadCache(45*time.Second, 8, func() time.Time { return now }),
		}
	}

	ginkgo.It("serves repeated ListFields calls from one download inside the ttl", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"A Task","vault":"private-personal"}]}`))
		})
		fields := []string{"id", "title", "status"}
		first, err := client.ListFields(ctx, "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		second, err := client.ListFields(ctx, "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(paths).To(gomega.Equal([]string{
			"/api/v1/tasks?fields=id,title,status",
		}))

		now = now.Add(46 * time.Second)
		_, err = client.ListFields(ctx, "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(paths).To(gomega.HaveLen(2))
	})

	ginkgo.It("lists the unfiltered goal list once and scopes it per vault", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[
				{"id":"g1","title":"Goal One","vault":"private-personal"},
				{"id":"g2","title":"Goal Two","vault":"seibert-personal"}]}`))
		})
		first, err := client.ListVault(ctx, "goal", "private-personal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveLen(1))
		gomega.Expect(first[0].Title).To(gomega.Equal("Goal One"))

		second, err := client.ListVault(ctx, "goal", "seibert-personal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(second[0].Title).To(gomega.Equal("Goal Two"))
		gomega.Expect(paths).To(gomega.Equal([]string{"/api/v1/goals?"}))
	})

	ginkgo.It("counts ListVault downloads, not cache hits", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[]}`))
		})
		for range 3 {
			_, err := client.ListVault(ctx, "task", "private-personal")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		gomega.Expect(client.ListVaultCalls()).To(gomega.Equal(int64(1)))
		gomega.Expect(paths).To(gomega.HaveLen(1))

		for _, vault := range []string{"seibert-personal", "third-vault"} {
			_, err := client.ListVault(ctx, "task", vault)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		gomega.Expect(client.ListVaultCalls()).To(gomega.Equal(int64(3)))
	})

	// ListFields is an unfiltered row-set download (the same row SET, narrower):
	// it counts as one ListAll download on a miss and not on a cache hit, so a
	// caller measuring a window with ListAllCalls sees the projection's fetches.
	ginkgo.It("counts ListFields downloads, not cache hits", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[]}`))
		})
		for range 3 {
			_, err := client.ListFields(ctx, "task", []string{"title"})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		gomega.Expect(client.ListAllCalls()).To(gomega.Equal(int64(1)))
		gomega.Expect(paths).To(gomega.HaveLen(1))
	})

	ginkgo.It("caches the ListFields fallback list once the server refuses the projection", func() {
		serve(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("fields") != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"g1","title":"A Goal","vault":"private-personal"}]}`))
		})
		fields := []string{"title", "status"}
		first, err := client.ListFields(ctx, "goal", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveLen(1))
		second, err := client.ListFields(ctx, "goal", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.Equal(first))

		// Two refused projection attempts, one successful unfiltered list.
		gomega.Expect(paths).To(gomega.Equal([]string{
			"/api/v1/goals?fields=title,status",
			"/api/v1/goals?",
			"/api/v1/goals?fields=title,status",
		}))
	})

	ginkgo.It("serves repeated ListVaultFields calls from one download", func() {
		serve(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"A Task","vault":"private-personal"}]}`))
		})
		rows, err := client.ListVaultFields(ctx, "task", "private-personal", []string{"id", "title"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))

		again, err := client.ListVaultFields(ctx, "task", "private-personal", []string{"id", "title"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(again).To(gomega.Equal(rows))
		gomega.Expect(paths).To(gomega.HaveLen(1))
	})

	ginkgo.It("serves a cache hit with a handful of allocations, not the decode", func() {
		// A hit must not allocate the decode it replaces, whatever the server's
		// row count — the allocation gate the optimisation is judged by.
		body := vaultListFixture(2000)
		serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		})
		fields := []string{"id", "title", "status"}
		_, err := client.ListFields(ctx, "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		hit := testing.AllocsPerRun(100, func() {
			rows, err := client.ListFields(ctx, "task", fields)
			if err != nil || len(rows) != 2000 {
				ginkgo.Fail(fmt.Sprintf("cached read failed: %v (%d rows)", err, len(rows)))
			}
		})
		gomega.Expect(hit).To(gomega.BeNumerically("<=", 12))
	})
})

// BenchmarkVaultAPIClientListFieldsCachedHit measures one cache hit against the
// decode it replaces; run with -benchmem to compare against
// BenchmarkListAllDecode.
func BenchmarkVaultAPIClientListFieldsCachedHit(b *testing.B) {
	body := vaultListFixture(15000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer server.Close()

	client := HTTPVaultAPIClient{
		BaseURL:   server.URL + "/api/v1",
		readCache: NewVaultReadCache(time.Minute, 8, nil),
	}
	ctx := context.Background()
	fields := []string{"id", "title", "status"}
	if _, err := client.ListFields(ctx, "task", fields); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rows, err := client.ListFields(ctx, "task", fields)
		if err != nil {
			b.Fatal(err)
		}
		if len(rows) != 15000 {
			b.Fatalf("expected 15000 rows, got %d", len(rows))
		}
	}
}

var _ = ginkgo.Describe("VaultReadCache.RowsAt", func() {
	ginkgo.It("stamps a fetched entry with the fetch start and serves it on a hit", func() {
		start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		now := start
		cache := NewVaultReadCache(45*time.Second, 4, func() time.Time { return now })
		rows := []VaultAPIRow{{ID: "1"}}
		fetch := func(context.Context) ([]VaultAPIRow, error) {
			now = now.Add(3 * time.Second)
			return rows, nil
		}
		got, at, err := cache.RowsAt(context.Background(), "k", fetch)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(rows))
		gomega.Expect(at.Equal(start)).To(gomega.BeTrue(), "the stamp is the fetch start")

		now = start.Add(40 * time.Second)
		got, at, err = cache.RowsAt(context.Background(), "k", func(context.Context) ([]VaultAPIRow, error) {
			ginkgo.Fail("a fresh entry must be served from the cache")
			return nil, nil
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(rows))
		gomega.Expect(at.Equal(start)).To(gomega.BeTrue(), "a hit reports the cached fetch start")
	})
})
