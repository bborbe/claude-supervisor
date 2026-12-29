// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// blockingSnapshotter hangs until its context ends, the shape of a wedged vault
// read. Prepare must bound it, or one subject would stall the whole loop.
type blockingSnapshotter struct{}

// Snapshot waits for the context and returns its error.
func (blockingSnapshotter) Snapshot(ctx context.Context, _ string) (Snapshot, error) {
	<-ctx.Done()
	return Snapshot{}, ctx.Err()
}

// lineCollector is a thread-safe log sink for the runner specs.
type lineCollector struct {
	mutex sync.Mutex
	lines []string
}

// logf records one formatted line.
func (c *lineCollector) logf(format string, args ...any) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.lines = append(c.lines, fmt.Sprintf(format, args...))
}

// count returns how many recorded lines contain the needle.
func (c *lineCollector) count(needle string) int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	found := 0
	for _, line := range c.lines {
		if strings.Contains(line, needle) {
			found++
		}
	}
	return found
}

var _ = ginkgo.Describe("writes a tick file from the wiring", func() {
	ginkgo.It("ticks a configured subject and writes its table file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cfg := withDiskSources(Config{
			Vault:            filepath.Join("..", "..", "testdata", "sweepgate", "vault"),
			Subjects:         []string{"Parity Topic"},
			StateDir:         filepath.Join(dir, "state"),
			SettledDir:       filepath.Join(dir, "settled"),
			FeedDir:          filepath.Join(dir, "feed"),
			HoldsPath:        filepath.Join(dir, "holds.json"),
			PredispatchDir:   filepath.Join(dir, "predispatch"),
			WorkerManagerDir: filepath.Join(dir, "worker-manager"),
			RegistryDir:      filepath.Join(dir, "sessions"),
			HeartbeatDir:     filepath.Join(dir, "heartbeat"),
			ToolMarkerDir:    filepath.Join(dir, "tools"),
			TranscriptDir:    filepath.Join(dir, "projects"),
			StoreURL:         "http://127.0.0.1:1",
			Now:              fixedClock(),
			Interval:         50 * time.Millisecond,
			ReadTimeout:      2 * time.Second,
			Logf:             func(string, ...any) {},
		})
		runner, err := NewTickRunner(cfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- runner.Run(ctx) }()

		tickPath := filepath.Join(cfg.StateDir, "parity-topic.tick.txt")
		var info os.FileInfo
		gomega.Eventually(func() bool {
			stat, statErr := os.Stat(tickPath)
			if statErr != nil {
				return false
			}
			info = stat
			return true
		}, 2*time.Second, 10*time.Millisecond).Should(gomega.BeTrue())

		ginkgo.GinkgoWriter.Printf("tick_file=%s mtime=%s\n", tickPath, info.ModTime())

		cancel()
		var runErr error
		select {
		case runErr = <-done:
		case <-time.After(2 * time.Second):
			ginkgo.Fail("runner did not stop after cancel")
		}
		gomega.Expect(errors.Is(runErr, context.Canceled)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("cancels a hanging read", func() {
	ginkgo.It("abandons the read and keeps ticking", func() {
		collector := &lineCollector{}
		cfg := withDiskSources(Config{
			Vault:       "unused",
			Subject:     "Parity Topic",
			Source:      blockingSnapshotter{},
			ReadTimeout: 10 * time.Millisecond,
			Now:         fixedClock(),
			Logf:        collector.logf,
		})
		runner := &TickRunner{
			Configs:  []Config{cfg},
			Interval: 20 * time.Millisecond,
			Logf:     collector.logf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- runner.Run(ctx) }()

		// The abandoned read must not wedge the loop: at least two passes have to
		// complete while the outer context is still live.
		gomega.Eventually(func() int {
			return collector.count("sweep-gate")
		}, 2*time.Second, 10*time.Millisecond).Should(gomega.BeNumerically(">=", 2))

		cancel()
		var runErr error
		select {
		case runErr = <-done:
		case <-time.After(2 * time.Second):
			ginkgo.Fail("runner did not stop after cancel")
		}
		ginkgo.GinkgoWriter.Printf("err=%v\n", runErr)
		gomega.Expect(errors.Is(runErr, context.Canceled)).To(gomega.BeTrue())
		gomega.Expect(collector.count("sweep-gate")).To(gomega.BeNumerically(">=", 2))
	})
})

var _ = ginkgo.Describe("wake on a verdict change", func() {
	ginkgo.It("is a no-op when no Wake is configured", func() {
		collector := &lineCollector{}
		runner := &TickRunner{}
		runner.wake(context.Background(), Config{Vault: "/v", Subject: "s"}, collector.logf)
		gomega.Expect(collector.count("WAKE")).To(gomega.Equal(0))
	})

	ginkgo.It("passes the subject and vault, and logs the wake's own line", func() {
		var gotSubject, gotVault string
		collector := &lineCollector{}
		runner := &TickRunner{}
		runner.wake(context.Background(), Config{
			Vault:   "/the/vault",
			Subject: "Deploy",
			Wake: func(_ context.Context, subject, vault string) string {
				gotSubject, gotVault = subject, vault
				return "WOKEN pane-1"
			},
		}, collector.logf)
		gomega.Expect(gotSubject).To(gomega.Equal("Deploy"))
		gomega.Expect(gotVault).To(gomega.Equal("/the/vault"))
		gomega.Expect(collector.count("WAKE ok (WOKEN pane-1)")).To(gomega.Equal(1))
	})

	ginkgo.It("logs a failure when the wake returns no line", func() {
		collector := &lineCollector{}
		runner := &TickRunner{}
		runner.wake(context.Background(), Config{
			Vault:   "/v",
			Subject: "s",
			Wake:    func(context.Context, string, string) string { return "" },
		}, collector.logf)
		gomega.Expect(collector.count("WAKE returned nothing")).To(gomega.Equal(1))
	})
})

// A sleeping manager's wake is refused, and the tick has already stored the digest by
// then — so without the sleep in the digest a change made during it is never delivered.
var _ = ginkgo.Describe("a subject that sleeps", func() {
	const taskPage = "25 Tasks/Next Task.md"

	ginkgo.DescribeTable("is woken exactly once when its sleep ends, though no row changes then",
		func(changeDuringSleep bool) {
			ctx := context.Background()
			vault := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.CopyFS(vault, os.DirFS(fixtureVault()))).To(gomega.Succeed())

			asleep := false
			woken, refused := 0, 0
			built := []*SharedReads{}
			runner := sharedPassRunner([]string{"Parity Goal"}, &built)
			runner.Configs[0].Vault = vault
			runner.Configs[0].Asleep = func(_ context.Context, subject, branch, vaultPath string) bool {
				gomega.Expect([]string{subject, branch, vaultPath}).
					To(gomega.Equal([]string{"Parity Goal", "goal", vault}))
				return asleep
			}
			runner.Configs[0].Wake = func(context.Context, string, string) string {
				if asleep {
					refused++
					return "SKIP skip:sleeping"
				}
				woken++
				return "WOKEN"
			}
			runner.tickOnce(ctx)
			runner.tickOnce(ctx)
			gomega.Expect(woken).To(gomega.Equal(1), "the first run has no stored digest")
			woken = 0

			asleep = true
			runner.tickOnce(ctx)
			if changeDuringSleep {
				page := filepath.Join(vault, taskPage)
				before, err := os.ReadFile(page)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				after := strings.Replace(string(before), "status: next", "status: in_progress", 1)
				gomega.Expect(after).NotTo(gomega.Equal(string(before)))
				gomega.Expect(os.WriteFile(page, []byte(after), 0o600)).To(gomega.Succeed())
				refusedBefore := refused
				runner.tickOnce(ctx)
				gomega.Expect(refused).To(gomega.Equal(refusedBefore + 1))
			}
			runner.tickOnce(ctx)
			gomega.Expect(woken).To(gomega.BeZero(), "nothing wakes it while it sleeps")

			asleep = false
			runner.tickOnce(ctx)
			runner.tickOnce(ctx)
			gomega.Expect(woken).To(gomega.Equal(1))
		},
		ginkgo.Entry("a row changed while it slept", true),
		ginkgo.Entry("nothing changed while it slept", false),
	)
})
