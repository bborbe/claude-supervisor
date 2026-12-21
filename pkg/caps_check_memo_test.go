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
})
