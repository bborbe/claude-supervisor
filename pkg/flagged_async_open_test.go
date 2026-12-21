// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type asyncBlockingOpenExecutor struct {
	entered chan struct{}
	release chan struct{}
}

func (b *asyncBlockingOpenExecutor) OpenRequest(context.Context, []OpenRow, string) []OpenVerdict {
	return nil
}

func (b *asyncBlockingOpenExecutor) OpenTick(_ context.Context, rows []OpenRow) []OpenVerdict {
	close(b.entered)
	<-b.release
	out := make([]OpenVerdict, len(rows))
	for i := range rows {
		out[i] = OpenVerdict{Branch: OpenBranchResume}
	}
	return out
}

var _ = ginkgo.Describe("the asynchronous tick open", func() {
	ginkgo.It("returns from the tick before the spawn finishes and logs the outcome later", func() {
		ctx := context.Background()
		now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		row := FlaggedRow{Kind: "task", Vault: "v", Name: "A", SessionID: "s1"}
		exec := &asyncBlockingOpenExecutor{entered: make(chan struct{}), release: make(chan struct{})}
		var mu sync.Mutex
		var lines []string
		tick := &FlaggedTick{
			Open:      exec,
			AsyncOpen: true,
			Logf: func(format string, args ...any) {
				mu.Lock()
				lines = append(lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
				mu.Unlock()
			},
		}

		result := &FlaggedTickResult{}
		tick.openPending(ctx, []FlaggedRow{row}, []bool{false}, map[string]time.Time{}, now, true, result)

		gomega.Eventually(func() bool {
			select {
			case <-exec.entered:
				return true
			default:
				return false
			}
		}).Should(gomega.BeTrue(), "the spawn must have started on the background goroutine")
		gomega.Expect(result.Opened).To(gomega.BeEmpty(), "the tick does not wait for the spawn")

		close(exec.release)
		tick.asyncOpenWG.Wait()
		mu.Lock()
		joined := strings.Join(lines, "\n")
		mu.Unlock()
		gomega.Expect(joined).To(gomega.ContainSubstring("flagged-tick opened=1"))
	})

	ginkgo.It("classifies an in-flight async row as running, not broken", func() {
		tick := &FlaggedTick{}
		row := FlaggedRow{Kind: "task", Vault: "v", Name: "A", Flag: true}
		entries := tick.classifyRowStatesWithInFlight(
			context.Background(),
			[]FlaggedRow{row},
			&FlaggedTickResult{},
			time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
			map[string]bool{row.Key(): true},
		)
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(entries[0].State).To(gomega.Equal(RowStateRunning))
	})

	ginkgo.It("keeps the synchronous path by default", func() {
		ctx := context.Background()
		now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		row := FlaggedRow{Kind: "task", Vault: "v", Name: "A", SessionID: "s1"}
		exec := &resumeOpenExecutor{}
		tick := &FlaggedTick{Open: exec}

		result := &FlaggedTickResult{}
		tick.openPending(ctx, []FlaggedRow{row}, []bool{false}, map[string]time.Time{}, now, true, result)

		gomega.Expect(exec.batches).To(gomega.HaveLen(1))
		gomega.Expect(result.Opened).To(gomega.HaveLen(1))
	})
})
