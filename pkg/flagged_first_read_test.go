// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// flakySource fails its first `failures` reads, then returns rows: a vault-api
// that is restarting when the daemon starts and comes up a moment later.
type flakySource struct {
	mutex    sync.Mutex
	calls    int
	failures int
	rows     []FlaggedRow
}

func (s *flakySource) Rows(context.Context) ([]FlaggedRow, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.calls++
	if s.calls <= s.failures {
		return nil, stderrors.New("vault-api unavailable")
	}
	return s.rows, nil
}

func (s *flakySource) count() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.calls
}

var _ = ginkgo.Describe("flagged tick first live read", func() {
	ginkgo.Describe("retries the first live read after a start", func() {
		// Restart → vault-api down → vault-api up, through the real Run loop. The
		// interval is an hour, so any second read inside the deadline can only be
		// the short first-read retry, and a published snapshot can only come from
		// the tick the first live read triggers. A persisted set seeds the cache, so
		// the tick serves it and withholds the count as `no-read-since-start` until
		// a read lands in this process.
		ginkgo.It("retries a failing read quickly and publishes once it lands", func() {
			rows := []FlaggedRow{rowWith("agent", "headless", "Task A")}
			source := &flakySource{failures: 5, rows: rows}
			tick := newTick(source, &recordingReopener{}, &recordingCaps{})
			tick.Interval = time.Hour
			tick.FirstReadRetry = 20 * time.Millisecond
			tick.CacheDir = ginkgo.GinkgoT().TempDir()
			gomega.Expect(saveFlaggedCache(
				context.Background(), tick.CacheDir, rows, tick.now().Add(-time.Minute),
			)).To(gomega.Succeed())
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); _ = tick.Run(ctx) }()
			defer func() { cancel(); <-done }()

			gomega.Eventually(tick.FlaggedAbstention, time.Second).
				Should(gomega.Equal(abstentionNoReadSinceStart))
			gomega.Eventually(tick.FlaggedAbstention, 2*time.Second).Should(gomega.BeEmpty())
			gomega.Eventually(func() bool {
				_, ok := tick.FlaggedStates()
				return ok
			}, time.Second).Should(gomega.BeTrue())
			gomega.Expect(source.count()).To(gomega.BeNumerically(">=", 6))
		})

		ginkgo.It("stops retrying once a read has landed", func() {
			source := &flakySource{failures: 0, rows: []FlaggedRow{}}
			tick := newTick(source, &recordingReopener{}, &recordingCaps{})
			tick.Interval = time.Hour
			tick.FirstReadRetry = 10 * time.Millisecond
			tick.CacheDir = ginkgo.GinkgoT().TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); _ = tick.Run(ctx) }()
			defer func() { cancel(); <-done }()

			gomega.Eventually(source.count, time.Second).Should(gomega.Equal(1))
			gomega.Consistently(source.count, 200*time.Millisecond).Should(gomega.Equal(1))
		})
	})
})
