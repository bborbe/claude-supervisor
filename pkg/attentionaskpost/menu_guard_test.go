// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("RegistryEntry", func() {
	ginkgo.It("returns nil for an empty session id", func() {
		gomega.Expect(attentionaskpost.RegistryEntry("", "/nonexistent")).To(gomega.BeNil())
	})

	ginkgo.It("finds the entry whose sessionId matches", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.json"),
			[]byte(`{"sessionId":"other"}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "b.json"),
			[]byte(`{"sessionId":"sess-1","role":"manager"}`), 0o600)).To(gomega.Succeed())
		entry := attentionaskpost.RegistryEntry("sess-1", dir)
		gomega.Expect(entry).NotTo(gomega.BeNil())
		gomega.Expect(entry["role"]).To(gomega.Equal("manager"))
	})

	ginkgo.It("fails open on an unparsable entry and a missing session", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "bad.json"),
			[]byte("not json"), 0o600)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.RegistryEntry("sess-1", dir)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("VaultPageNames", func() {
	ginkgo.It("collects lowercased topic and goal titles across vaults", func() {
		root := ginkgo.GinkgoT().TempDir()
		mk := func(p string) {
			gomega.Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(p, []byte("x"), 0o600)).To(gomega.Succeed())
		}
		mk(filepath.Join(root, "v1", "23 Topics", "My Topic.md"))
		mk(filepath.Join(root, "v1", "24 Goals", "My Goal.md"))
		mk(filepath.Join(root, "v1", "23 Goals", "Old Goal.md"))
		gomega.Expect(os.Setenv("OBSIDIAN_DIR", root)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("OBSIDIAN_DIR") }()

		topics, goals := attentionaskpost.VaultPageNames()
		gomega.Expect(topics).To(gomega.HaveKeyWithValue("my topic", "My Topic"))
		gomega.Expect(goals).To(gomega.HaveKeyWithValue("my goal", "My Goal"))
		gomega.Expect(goals).To(gomega.HaveKeyWithValue("old goal", "Old Goal"))
	})

	ginkgo.It("lowercases non-ASCII page titles the way ManagerSubject looks them up", func() {
		root := ginkgo.GinkgoT().TempDir()
		mk := func(p string) {
			gomega.Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(p, []byte("x"), 0o600)).To(gomega.Succeed())
		}
		mk(filepath.Join(root, "v1", "23 Topics", "Straße.md"))
		gomega.Expect(os.Setenv("OBSIDIAN_DIR", root)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("OBSIDIAN_DIR") }()

		topics, goals := attentionaskpost.VaultPageNames()
		gomega.Expect(topics).To(gomega.HaveKeyWithValue("straße", "Straße"))
		kind, title := attentionaskpost.ManagerSubject("Straße Manager", topics, goals)
		gomega.Expect(kind).To(gomega.Equal("topic"))
		gomega.Expect(title).To(gomega.Equal("Straße"))
	})

	ginkgo.It("degrades to empty maps when the root is missing", func() {
		gomega.Expect(os.Setenv("OBSIDIAN_DIR", "/nonexistent-root")).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("OBSIDIAN_DIR") }()
		topics, goals := attentionaskpost.VaultPageNames()
		gomega.Expect(topics).To(gomega.BeEmpty())
		gomega.Expect(goals).To(gomega.BeEmpty())
	})
})
