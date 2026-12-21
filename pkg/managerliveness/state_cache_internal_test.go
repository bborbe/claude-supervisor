// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

var _ = ginkgo.Describe("the shared state cache", func() {
	var stateDir string

	ginkgo.BeforeEach(func() {
		stateDir = ginkgo.GinkgoT().TempDir()
	})

	newRunner := func(cache *StateCache) *Runner {
		return &Runner{Config: Config{StateDir: stateDir}, StateCache: cache, runCtx: context.Background()}
	}

	ginkgo.It("serves an unchanged state file from the cache across invocations", func() {
		cadence := filepath.Join(stateDir, "goal--x.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("300\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(cadence, old, old)).To(gomega.Succeed())

		cache := NewStateCache()
		reads := 0
		cache.readFile = func(path string) ([]byte, error) {
			reads++
			return os.ReadFile(path)
		}

		interval, ok := newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(300))
		gomega.Expect(reads).To(gomega.Equal(1))

		// A second invocation with unchanged listing facts reads nothing.
		interval, ok = newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(300))
		gomega.Expect(reads).To(gomega.Equal(1))
	})

	ginkgo.It("re-reads a state file whose size or mtime moved", func() {
		cadence := filepath.Join(stateDir, "goal--x.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("300\n"), 0o644)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(cadence, old, old)).To(gomega.Succeed())

		cache := NewStateCache()
		reads := 0
		cache.readFile = func(path string) ([]byte, error) {
			reads++
			return os.ReadFile(path)
		}
		_, _ = newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(reads).To(gomega.Equal(1))

		gomega.Expect(os.WriteFile(cadence, []byte("6000\n"), 0o644)).To(gomega.Succeed())
		recent := time.Now().Add(-5 * time.Second)
		gomega.Expect(os.Chtimes(cadence, recent, recent)).To(gomega.Succeed())

		interval, ok := newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(6000))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("re-reads a file whose mtime is not strictly older than the read", func() {
		cadence := filepath.Join(stateDir, "goal--x.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("300\n"), 0o644)).To(gomega.Succeed())
		// The first read's mtime is in the future, so the cached entry's mtime is
		// never strictly older than its readAt.
		future := time.Now().Add(time.Hour)
		gomega.Expect(os.Chtimes(cadence, future, future)).To(gomega.Succeed())

		cache := NewStateCache()
		reads := 0
		cache.readFile = func(path string) ([]byte, error) {
			reads++
			return os.ReadFile(path)
		}
		_, _ = newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(reads).To(gomega.Equal(1))

		// Same size and the SAME mtime: only the readAt guard can force a re-read.
		gomega.Expect(os.WriteFile(cadence, []byte("700\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(cadence, future, future)).To(gomega.Succeed())

		interval, ok := newRunner(cache).declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(700))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("resolves the pre-split legacy twin from the listing", func() {
		legacy := filepath.Join(stateDir, "x.cadence")
		gomega.Expect(os.WriteFile(legacy, []byte("300\n"), 0o644)).To(gomega.Succeed())
		runner := newRunner(NewStateCache())

		path, isLegacy := runner.stateResolve("goal--x", "cadence")
		gomega.Expect(path).To(gomega.Equal(legacy))
		gomega.Expect(isLegacy).To(gomega.BeTrue())
	})

	ginkgo.It("falls back to direct os reads when the bulk listing fails", func() {
		gomega.Expect(os.WriteFile(
			filepath.Join(stateDir, "goal--x.cadence"), []byte("300\n"), 0o644,
		)).To(gomega.Succeed())
		cache := NewStateCache()
		cache.scanDir = func(ctx context.Context, dir string) ([]bulkdir.Entry, error) {
			return nil, errors.New("bulk scan failed")
		}
		runner := newRunner(cache)
		gomega.Expect(runner.stateScan().failed).To(gomega.BeTrue())

		interval, ok := runner.declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(300))
	})
})
