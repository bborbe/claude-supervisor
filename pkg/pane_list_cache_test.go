// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingPaneDriver counts List calls and returns a fixed listing or error.
type countingPaneDriver struct {
	PaneDriver
	mu    sync.Mutex
	calls int
	panes []PaneRecord
	err   error
	block chan struct{}
}

func (d *countingPaneDriver) List(context.Context) ([]PaneRecord, error) {
	if d.block != nil {
		<-d.block
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	return d.panes, d.err
}

func (d *countingPaneDriver) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

var _ = ginkgo.Describe("CachedPaneLister", func() {
	var (
		now    time.Time
		clock  func() time.Time
		driver *countingPaneDriver
		cached PaneDriver
	)

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
		clock = func() time.Time { return now }
		driver = &countingPaneDriver{panes: []PaneRecord{{PaneID: 11, TTYName: "/dev/ttys008"}}}
		cached = NewCachedPaneLister(driver, time.Second, clock)
	})

	ginkgo.It("serves the listing from cache inside the ttl", func() {
		first, err := cached.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveLen(1))

		now = now.Add(500 * time.Millisecond)
		second, err := cached.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(driver.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("lists again once the ttl has passed", func() {
		_, err := cached.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		now = now.Add(2 * time.Second)
		_, err = cached.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(driver.callCount()).To(gomega.Equal(2))
	})

	ginkgo.It("never caches a failed listing", func() {
		driver.err = errors.New(context.Background(), "mux wedged")
		_, err := cached.List(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())

		driver.err = nil
		panes, err := cached.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(panes).To(gomega.HaveLen(1))
		gomega.Expect(driver.callCount()).To(gomega.Equal(2))
	})

	ginkgo.It("collapses a concurrent burst to one listing", func() {
		driver.block = make(chan struct{})
		errs := make(chan error, 8)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := cached.List(context.Background())
				errs <- err
			}()
		}
		// Let every caller reach the lock, then release the one inner listing.
		time.Sleep(50 * time.Millisecond)
		close(driver.block)
		wg.Wait()
		close(errs)
		for err := range errs {
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		gomega.Expect(driver.callCount()).To(gomega.Equal(1))
	})

	ginkgo.It("returns the inner driver unchanged for a non-positive ttl", func() {
		gomega.Expect(NewCachedPaneLister(driver, 0, clock)).To(gomega.BeIdenticalTo(driver))
	})
})
