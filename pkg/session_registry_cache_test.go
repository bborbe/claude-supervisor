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

// registryCountingReader records every filesystem access the registry makes, so a test
// can assert how many directory listings one lookup costs.
type registryCountingReader struct {
	inner   DirReader
	readDir int
	read    int
	stat    int
}

func (c *registryCountingReader) ReadDir(name string) ([]os.DirEntry, error) {
	c.readDir++
	return c.inner.ReadDir(name)
}

func (c *registryCountingReader) ReadFile(name string) ([]byte, error) {
	c.read++
	return c.inner.ReadFile(name)
}

func (c *registryCountingReader) Stat(name string) (os.FileInfo, error) {
	c.stat++
	return c.inner.Stat(name)
}

var _ = ginkgo.Describe("SessionRegistry cache", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	// resolverOf asserts the concrete registry offers the single-lookup half. A
	// checked assertion keeps forcetypeassert quiet and fails loudly if the
	// method ever disappears.
	resolverOf := func(registry SessionRegistry) RegistryResolver {
		resolver, ok := registry.(RegistryResolver)
		gomega.Expect(ok).To(gomega.BeTrue())
		return resolver
	}

	ginkgo.It("reads the registry directory once when cold and never again once warm", func() {
		// One activity request resolves cwd and location together. On the old
		// path that was two listings (Cwd then Location); a handler that never
		// reads would be zero. The box is red at both, so both are asserted.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "cold", Status: "busy", Cwd: "/tmp",
		})
		counter := &registryCountingReader{inner: osDirReader{}}
		registry := NewSessionRegistryWithReader(dir, counter)

		cwd, location, err := resolverOf(registry).Resolve(ctx, "cold")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).NotTo(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/tmp"))
		gomega.Expect(location).To(gomega.HaveSuffix("a.json"))
		gomega.Expect(counter.readDir).To(gomega.Equal(1))

		_, _, err = resolverOf(registry).Resolve(ctx, "cold")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counter.readDir).To(gomega.Equal(1), "a warm lookup must not re-list")
		gomega.Expect(counter.stat).To(gomega.BeNumerically(">", 0))
	})

	ginkgo.It("re-reads a file whose mtime moved", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "moving", Cwd: "/before",
		})
		registry := NewSessionRegistry(dir)

		cwd, _, err := resolverOf(registry).Resolve(ctx, "moving")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/before"))

		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "moving", Cwd: "/after",
		})
		later := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())

		cwd, _, err = resolverOf(registry).Resolve(ctx, "moving")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/after"))
	})

	ginkgo.It("picks up an added file with no existing file changing", func() {
		// The directory-mtime gate is what this exercises: the cached listing is
		// stale, but no already-listed file moved.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "first", Cwd: "/tmp",
		})
		registry := NewSessionRegistry(dir)

		_, _, err := resolverOf(registry).Resolve(ctx, "first")
		gomega.Expect(err).To(gomega.BeNil())

		writeRegistryEntryNamed(dir, "b", registryFile{
			PID: os.Getpid(), SessionID: "second", Cwd: "/var",
		})

		cwd, _, err := resolverOf(registry).Resolve(ctx, "second")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).NotTo(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/var"))
	})

	ginkgo.It("forgets a session whose file was removed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "leaving", Cwd: "/tmp",
		})
		registry := NewSessionRegistry(dir)

		_, _, err := resolverOf(registry).Resolve(ctx, "leaving")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())

		cwd, location, err := resolverOf(registry).Resolve(ctx, "leaving")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).To(gomega.BeNil())
		gomega.Expect(location).To(gomega.BeEmpty())
	})

	ginkgo.It("does not serve another session's cwd when a pid-keyed file is reused", func() {
		// The registry is pid-keyed, so a recycled pid rewrites an existing file
		// under a new session id. The index still names that path for the old id,
		// and answering with the new session's cwd would be worse than a 404.
		dir := ginkgo.GinkgoT().TempDir()
		path := writeRegistryEntryNamed(dir, "pid-1", registryFile{
			PID: os.Getpid(), SessionID: "old-session", Cwd: "/old",
		})
		registry := NewSessionRegistry(dir)

		_, _, err := resolverOf(registry).Resolve(ctx, "old-session")
		gomega.Expect(err).To(gomega.BeNil())

		writeRegistryEntryNamed(dir, "pid-1", registryFile{
			PID: os.Getpid(), SessionID: "new-session", Cwd: "/new",
		})
		later := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())

		cwd, location, err := resolverOf(registry).Resolve(ctx, "old-session")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).To(gomega.BeNil())
		gomega.Expect(location).To(gomega.BeEmpty())

		cwd, _, err = resolverOf(registry).Resolve(ctx, "new-session")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).NotTo(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/new"))
	})

	ginkgo.It("does not cache an unparseable file as an absence", func() {
		// A half-written file is skipped, but the next read must try again: a
		// cached absence would hide the session for as long as the process lives.
		dir := ginkgo.GinkgoT().TempDir()
		path := writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "partial", Cwd: "/tmp",
		})
		gomega.Expect(os.WriteFile(path, []byte("{not json"), 0o600)).To(gomega.Succeed())
		counter := &registryCountingReader{inner: osDirReader{}}
		registry := NewSessionRegistryWithReader(dir, counter)

		cwd, _, err := resolverOf(registry).Resolve(ctx, "partial")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).To(gomega.BeNil())
		readsAfterMiss := counter.read

		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "partial", Cwd: "/recovered",
		})
		later := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())

		cwd, _, err = resolverOf(registry).Resolve(ctx, "partial")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).NotTo(gomega.BeNil())
		gomega.Expect(*cwd).To(gomega.Equal("/recovered"))
		// The recovery must come from a fresh read, not from a cached absence: an
		// implementation that remembered the failure would pass the assertion
		// above without ever touching the file again.
		gomega.Expect(counter.read).To(gomega.BeNumerically(">", readsAfterMiss))
	})

	ginkgo.It("returns nil cwd and an empty location for an unlisted session", func() {
		// The activity route falls back to the supervisor only on a nil cwd and
		// 404s only when both are absent, so the distinction must survive.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "a", registryFile{
			PID: os.Getpid(), SessionID: "listed", Cwd: "/tmp",
		})

		cwd, location, err := resolverOf(NewSessionRegistry(dir)).Resolve(ctx, "absent")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cwd).To(gomega.BeNil())
		gomega.Expect(location).To(gomega.BeEmpty())
	})
})
