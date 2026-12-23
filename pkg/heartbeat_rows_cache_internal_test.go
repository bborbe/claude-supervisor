// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type countingHeartbeatRowsSource struct {
	mu    sync.Mutex
	calls int
	rows  []HeartbeatRow
	err   error
	block chan struct{}
}

func (c *countingHeartbeatRowsSource) Rows(ctx context.Context) ([]HeartbeatRow, error) {
	c.mu.Lock()
	c.calls++
	block := c.block
	rows, err := c.rows, c.err
	c.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return rows, err
}

func (c *countingHeartbeatRowsSource) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

var _ = ginkgo.Describe("HeartbeatRowsCache", func() {
	var (
		ctx   context.Context
		now   time.Time
		inner *countingHeartbeatRowsSource
		cache *HeartbeatRowsCache
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		inner = &countingHeartbeatRowsSource{
			rows: []HeartbeatRow{{SessionID: "s1"}},
		}
		cache = NewHeartbeatRowsCache(2*time.Second, func() time.Time { return now }, inner.Rows)
	})

	ginkgo.It("serves a second read inside the TTL from the cached list", func() {
		first, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		now = now.Add(time.Second)
		second, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(inner.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("re-reads after the TTL expires", func() {
		_, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		now = now.Add(2 * time.Second)
		_, err = cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(2))
	})

	ginkgo.It("caches an empty result", func() {
		inner.rows = nil
		rows, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
		_, err = cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("does not cache an error", func() {
		inner.err = errors.New("store down")
		_, err := cache.Rows(ctx)
		gomega.Expect(err).ToNot(gomega.BeNil())
		inner.err = nil
		rows, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(inner.callCount()).To(gomega.Equal(2))
	})

	ginkgo.It("collapses concurrent misses into one load", func() {
		inner.block = make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer ginkgo.GinkgoRecover()
				rows, err := cache.Rows(ctx)
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(rows).To(gomega.HaveLen(1))
			}()
		}
		gomega.Eventually(inner.callCount).Should(gomega.Equal(1))
		close(inner.block)
		wg.Wait()

		gomega.Expect(inner.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("bypasses the cache when the TTL is zero", func() {
		cache = NewHeartbeatRowsCache(0, func() time.Time { return now }, inner.Rows)
		_, err := cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(2))
	})
})
