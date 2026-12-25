// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

var _ = ginkgo.Describe("FeedCache", func() {
	ginkgo.It("folds the feed incrementally and sees a changed log after the TTL", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.events.jsonl")
		tick := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		appendTo(path, openI1+"\n", &tick)
		cfg := Config{FeedDir: dir, StoreURL: "http://127.0.0.1:1"}
		cache := NewFeedCache()
		clock := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		cache.cache.now = func() time.Time { return clock }
		listings := 0
		cache.cache.scanDir = func(ctx context.Context, name string) ([]bulkdir.Entry, error) {
			listings++
			return bulkdir.ScanDir(ctx, name)
		}

		feed, all, err := cache.ReadFeedRecords(context.Background(), cfg, fixedNow)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(feed).To(gomega.HaveKey("s1"))
		gomega.Expect(all).NotTo(gomega.BeEmpty())
		gomega.Expect(listings).To(gomega.Equal(1))

		// A second read inside the TTL reuses the listing and the fold.
		_, _, err = cache.ReadFeedRecords(context.Background(), cfg, fixedNow)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(listings).To(gomega.Equal(1))

		// A changed log is folded on the next read after the TTL.
		appendTo(path, closeI1+"\n", &tick)
		clock = clock.Add(3 * time.Second)
		feed, _, err = cache.ReadFeedRecords(context.Background(), cfg, fixedNow)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(feed["s1"].State).To(gomega.Equal("answered"))
		gomega.Expect(listings).To(gomega.Equal(2))
	})
})
