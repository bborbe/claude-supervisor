// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync/atomic"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingSpawnCaps counts CheckWorker calls, so a spec can assert the memo
// answered from the first call.
type countingSpawnCaps struct {
	calls atomic.Int64
}

func (c *countingSpawnCaps) CheckWorker(_ context.Context, _ string, _ bool) error {
	c.calls.Add(1)
	return nil
}

func (c *countingSpawnCaps) CheckManager(
	_ context.Context,
	_ string,
	_ []string,
	_ bool,
) error {
	return nil
}

func (c *countingSpawnCaps) ReserveStart(_ context.Context) error { return nil }

var _ = ginkgo.Describe("the per-pass spawn-caps memo", func() {
	ctx := context.Background()

	ginkgo.It("asks CheckWorker once per (mode, operatorNamed) in one pass", func() {
		caps := &countingSpawnCaps{}
		memo := newCapsCheckMemo(caps)

		gomega.Expect(memo.check(ctx, "headless", true)).NotTo(gomega.HaveOccurred())
		gomega.Expect(memo.check(ctx, "headless", true)).NotTo(gomega.HaveOccurred())
		gomega.Expect(caps.calls.Load()).To(gomega.Equal(int64(1)))

		gomega.Expect(memo.check(ctx, "interactive", true)).NotTo(gomega.HaveOccurred())
		gomega.Expect(caps.calls.Load()).To(gomega.Equal(int64(2)))

		// A new pass reads the census again.
		gomega.Expect(newCapsCheckMemo(caps).check(ctx, "headless", true)).
			NotTo(gomega.HaveOccurred())
		gomega.Expect(caps.calls.Load()).To(gomega.Equal(int64(3)))
	})

	ginkgo.It("answers nil for a nil caps", func() {
		memo := newCapsCheckMemo(nil)
		gomega.Expect(memo.check(ctx, "headless", false)).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("shares one census across the keys of a pass when the caps value exposes a snapshot", func() {
		caps := &snapshotSpawnCaps{limit: 50}
		memo := newCapsCheckMemo(caps)

		gomega.Expect(memo.check(ctx, "headless", true)).NotTo(gomega.HaveOccurred())
		gomega.Expect(memo.check(ctx, "interactive", false)).NotTo(gomega.HaveOccurred())

		gomega.Expect(caps.snapshots.Load()).To(gomega.Equal(int64(1)))
		gomega.Expect(caps.counts.Load()).To(gomega.Equal(int64(1)))
		gomega.Expect(caps.calls.Load()).To(gomega.Equal(int64(0)))

		// A new pass reads the census again.
		gomega.Expect(newCapsCheckMemo(caps).check(ctx, "headless", true)).
			NotTo(gomega.HaveOccurred())
		gomega.Expect(caps.snapshots.Load()).To(gomega.Equal(int64(2)))
		gomega.Expect(caps.counts.Load()).To(gomega.Equal(int64(2)))
	})
})

// snapshotSpawnCaps is a SpawnCaps that answers through a shared snapshot, so a
// spec can assert the census is built once for two keys of one pass.
type snapshotSpawnCaps struct {
	countingSpawnCaps
	snapshots atomic.Int64
	counts    atomic.Int64
	limit     int
}

func (c *snapshotSpawnCaps) workerCapsSnapshotFor(
	_ context.Context, _ string,
) *workerCapsSnapshot {
	c.snapshots.Add(1)
	limit := c.limit
	return &workerCapsSnapshot{
		axes: SpawnAxes{Worker: ConcurrentLimits{Limit: &limit}},
		count: func(context.Context) (workerModeCounts, error) {
			c.counts.Add(1)
			return workerModeCounts{}, nil
		},
	}
}
