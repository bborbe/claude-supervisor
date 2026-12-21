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

var _ = ginkgo.Describe("SessionRegistry.ResolveMany", func() {
	ctx := context.Background()

	ginkgo.It("resolves many sessions from one listing", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "s1", Status: "busy", Cwd: "/tmp/a",
		})
		writeRegistryEntryNamed(dir, "b", registryFile{
			PID: os.Getpid(), SessionID: "s2", Status: "idle", Cwd: "/tmp/b",
		})
		clock := time.Unix(1_800_000_000, 0)
		counter := &registryCountingReader{inner: osDirReader{}}
		registry := &sessionRegistry{
			dir:    dir,
			reader: counter,
			now:    func() time.Time { return clock },
		}

		resolved, err := registry.ResolveMany(ctx, []string{"s1", "s2", "absent"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counter.readDir).To(gomega.Equal(1), "one listing answers every id")
		gomega.Expect(resolved).To(gomega.HaveLen(2))
		gomega.Expect(resolved["s1"].Cwd).NotTo(gomega.BeNil())
		gomega.Expect(*resolved["s1"].Cwd).To(gomega.Equal("/tmp/a"))
		gomega.Expect(resolved["s1"].Location).NotTo(gomega.BeEmpty())
		gomega.Expect(*resolved["s2"].Cwd).To(gomega.Equal("/tmp/b"))
		_, listed := resolved["absent"]
		gomega.Expect(listed).To(gomega.BeFalse())
	})

	ginkgo.It("agrees with Resolve per id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "s1", Status: "busy", Cwd: "/tmp/a",
		})
		registry := NewSessionRegistry(dir)
		resolver, ok := registry.(RegistryResolver)
		gomega.Expect(ok).To(gomega.BeTrue())
		wantCwd, wantLocation, err := resolver.Resolve(ctx, "s1")
		gomega.Expect(err).To(gomega.BeNil())
		batchResolver, ok := registry.(RegistryBatchResolver)
		gomega.Expect(ok).To(gomega.BeTrue())
		resolved, err := batchResolver.ResolveMany(ctx, []string{"s1", "absent"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved["s1"].Cwd).NotTo(gomega.BeNil())
		gomega.Expect(*resolved["s1"].Cwd).To(gomega.Equal(*wantCwd))
		gomega.Expect(resolved["s1"].Location).To(gomega.Equal(wantLocation))
		_, listed := resolved["absent"]
		gomega.Expect(listed).To(gomega.BeFalse())
	})
})
