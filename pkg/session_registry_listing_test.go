// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("SessionRegistry listing cache", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("serves the cached listing inside the TTL and rebuilds after it", func() {
		// The sessions-list route calls entries on every poll. A ReadDir plus one
		// Info per file per request is the residual this TTL removes, so the test
		// counts directory listings rather than asserting a timing.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "s1", Status: "busy", Cwd: "/tmp",
		})
		clock := time.Unix(1_800_000_000, 0)
		counter := &registryCountingReader{inner: osDirReader{}}
		registry := &sessionRegistry{
			dir:    dir,
			reader: counter,
			now:    func() time.Time { return clock },
		}

		_, err := registry.Live(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counter.readDir).To(gomega.Equal(1))

		_, err = registry.Live(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counter.readDir).To(gomega.Equal(1), "a poll inside the TTL must not re-list")

		clock = clock.Add(registryListingTTL)
		_, err = registry.Live(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counter.readDir).To(gomega.Equal(2), "the TTL expiring must force a rebuild")
	})

	ginkgo.It("picks up a session added after the TTL expires", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "first", Status: "busy", Cwd: "/tmp",
		})
		clock := time.Unix(1_800_000_000, 0)
		registry := &sessionRegistry{
			dir:    dir,
			reader: osDirReader{},
			now:    func() time.Time { return clock },
		}

		live, err := registry.Live(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(live).To(gomega.HaveLen(1))

		writeRegistryEntryNamed(dir, "b", registryFile{
			PID: os.Getpid(), SessionID: "second", Status: "busy", Cwd: "/tmp",
		})
		clock = clock.Add(registryListingTTL)

		live, err = registry.Live(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(live).To(gomega.HaveLen(2))
	})

	ginkgo.It("resolves a session through Resolve without listing the directory again", func() {
		// Resolve must not depend on the listing TTL: it stats its own file, which
		// is what keeps the hot route fresh while the list route is cheap. Counting
		// ReadDir across both calls is the property — asserting only the returned
		// cwd would pass for any implementation that re-listed.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "moving", Cwd: "/before",
		})
		clock := time.Unix(1_800_000_000, 0)
		counter := &registryCountingReader{inner: osDirReader{}}
		registry := &sessionRegistry{
			dir:    dir,
			reader: counter,
			now:    func() time.Time { return clock },
		}

		cwd, _, err := registry.Resolve(ctx, "moving")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/before"))
		afterFirst := counter.readDir

		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "moving", Cwd: "/after",
		})
		path := dir + "/a.json"
		later := clock.Add(2 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())

		cwd, _, err = registry.Resolve(ctx, "moving")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/after"))
		gomega.Expect(counter.readDir).To(gomega.Equal(afterFirst),
			"Resolve must re-read the file, not re-list the directory")
	})
})
