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

type countingRowStateRowsSource struct {
	mu    sync.Mutex
	calls int
	rows  []VaultAPIRow
	err   error
	block chan struct{}
}

func (c *countingRowStateRowsSource) ListRows(
	ctx context.Context, _, _ string,
) ([]VaultAPIRow, error) {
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

func (c *countingRowStateRowsSource) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

var _ = ginkgo.Describe("RowStateRowsCache", func() {
	var (
		ctx   context.Context
		now   time.Time
		inner *countingRowStateRowsSource
		cache *RowStateRowsCache
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		inner = &countingRowStateRowsSource{
			rows: []VaultAPIRow{{Title: "T", SessionID: "s1"}},
		}
		cache = NewRowStateRowsCache(2*time.Second, func() time.Time { return now }, inner)
	})

	ginkgo.It("serves a second read inside the TTL from the cached list", func() {
		first, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		now = now.Add(time.Second)
		second, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(inner.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("re-lists after the TTL expires", func() {
		_, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		now = now.Add(2 * time.Second)
		_, err = cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(2))
	})

	ginkgo.It("keys the cache per vault and kind", func() {
		_, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.ListRows(ctx, "goal", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.ListRows(ctx, "task", "other")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(3))
	})

	ginkgo.It("does not cache an error", func() {
		inner.err = errors.New("vault-api down")
		_, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).ToNot(gomega.BeNil())
		inner.err = nil
		rows, err := cache.ListRows(ctx, "task", "private-personal")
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
				rows, err := cache.ListRows(ctx, "task", "private-personal")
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
		cache = NewRowStateRowsCache(0, func() time.Time { return now }, inner)
		_, err := cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.ListRows(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.callCount()).To(gomega.Equal(2))
	})
})
