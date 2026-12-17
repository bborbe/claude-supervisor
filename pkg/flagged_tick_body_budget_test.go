// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// blockingLedger never returns until its context ends. It is what an unavailable
// store does to one tick body: the read is bounded by the caller's context, and
// without a budget the caller has none.
type blockingLedger struct{}

func (blockingLedger) Rows(ctx context.Context) ([]LedgerRow, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Post and Patch satisfy LedgerReader; the tick never writes through it.
func (blockingLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (blockingLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

var _ = ginkgo.Describe("flagged tick body budget", func() {
	ginkgo.It("keeps ticking when one body outlasts the interval", func() {
		// The body blocks on the ledger, which is the shape measured in the live
		// daemon: `read_duration` stays at 1 s because the read runs on the
		// refresh goroutine, while the body itself never returns and every tick
		// behind it is coalesced away by time.NewTicker.
		var mutex sync.Mutex
		summaries := 0
		tick := newTick(staticSource{}, &recordingReopener{}, &recordingCaps{})
		tick.Interval = 20 * time.Millisecond
		tick.BodyBudget = 5 * time.Millisecond
		tick.Ledger = blockingLedger{}
		tick.Logf = func(format string, args ...any) {
			if !strings.Contains(format, "read_duration=") {
				return
			}
			mutex.Lock()
			summaries++
			mutex.Unlock()
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tick.Run(ctx) }()

		// Three completed bodies is what a budget buys: the first body is bounded,
		// the loop comes back, and the tick runs again. Without one the first body
		// never returns and the count stays at zero.
		gomega.Eventually(func() int {
			mutex.Lock()
			defer mutex.Unlock()
			return summaries
		}, 2*time.Second).Should(gomega.BeNumerically(">=", 3))
		cancel()
		// Join Run: it writes the row cache on the way out, so returning while it
		// is still running would race the spec's TempDir cleanup.
		gomega.Eventually(done, time.Second).Should(gomega.Receive())
	})

	ginkgo.It("defaults the budget to half the interval", func() {
		// Half the interval leaves the loop slack: a body that hits the budget
		// returns before the next tick is due.
		gomega.Expect((&FlaggedTick{}).bodyBudget(2 * time.Minute)).To(gomega.Equal(time.Minute))
		gomega.Expect((&FlaggedTick{BodyBudget: 30 * time.Second}).bodyBudget(2 * time.Minute)).
			To(gomega.Equal(30 * time.Second))
	})
})
