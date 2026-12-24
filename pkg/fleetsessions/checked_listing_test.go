// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs live in package fleetsessions (not fleetsessions_test) because the
// checked listing helpers are unexported; they run under TestFleetSessions.
var _ = ginkgo.Describe("checked task-index listing", func() {
	ginkgo.BeforeEach(func() {
		if os.Geteuid() == 0 {
			ginkgo.Skip("root bypasses directory and file permissions")
		}
	})

	ginkgo.It("reports an unreadable vault directory as an incomplete listing", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		pages := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(pages, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(pages, "Task One.md"),
			[]byte("---\nclaude_session_id: s1\n---\n"),
			0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(vault, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(vault, 0o750) })

		cfg := Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{realPath(vault): {"25 Tasks"}},
		}
		_, ok := listPageFilesChecked(context.Background(), cfg)
		gomega.Expect(ok).To(gomega.BeFalse(), "an unreadable vault must not read as a complete listing")
		_, failure := BuildTaskIndexChecked(context.Background(), cfg)
		gomega.Expect(failure).ToNot(gomega.BeEmpty())
	})

	ginkgo.It("reports an unreadable task directory as an incomplete listing", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		pages := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(pages, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(pages, "Task One.md"),
			[]byte("---\nclaude_session_id: s1\n---\n"),
			0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(pages, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(pages, 0o750) })

		cfg := Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{realPath(vault): {"25 Tasks"}},
		}
		_, ok := listPageFilesChecked(context.Background(), cfg)
		gomega.Expect(ok).To(gomega.BeFalse(), "an unreadable task directory must not read as a complete listing")
	})

	ginkgo.It("reports a per-page read failure from BuildTaskIndexChecked", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		pages := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(pages, 0o750)).To(gomega.Succeed())
		page := filepath.Join(pages, "Task One.md")
		gomega.Expect(os.WriteFile(
			page, []byte("---\nclaude_session_id: s1\n---\n"), 0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(page, 0o600) })

		cfg := Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{realPath(vault): {"25 Tasks"}},
		}
		_, failure := BuildTaskIndexChecked(context.Background(), cfg)
		gomega.Expect(failure).To(gomega.ContainSubstring("could not be read"))
	})

	ginkgo.It("reports a per-page read failure from TaskIndexCache.IndexChecked", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		pages := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(pages, 0o750)).To(gomega.Succeed())
		page := filepath.Join(pages, "Task One.md")
		gomega.Expect(os.WriteFile(
			page, []byte("---\nclaude_session_id: s1\n---\n"), 0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(page, 0o600) })

		cfg := Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{realPath(vault): {"25 Tasks"}},
		}
		cache := NewTaskIndexCache()
		_, failure := cache.IndexChecked(context.Background(), cfg)
		gomega.Expect(failure).To(gomega.ContainSubstring("could not be read"))
	})

	ginkgo.It("reports a readable vault as a complete listing and scopes stamped titles to their directory", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		pages := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(pages, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(pages, "Task One.md"),
			[]byte("---\nclaude_session_id: 11111111-2222-3333-4444-555555555555\n---\n"),
			0o600,
		)).To(gomega.Succeed())

		cfg := Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{realPath(vault): {"25 Tasks"}},
		}
		index, failure := BuildTaskIndexChecked(context.Background(), cfg)
		gomega.Expect(failure).To(gomega.BeEmpty())
		gomega.Expect(index.Meta["11111111-2222-3333-4444-555555555555"].Title).To(gomega.Equal("Task One"))
		gomega.Expect(index.TitleStampedIn("Task One", pages)).To(gomega.BeTrue())
		gomega.Expect(index.TitleStampedIn("Task One", filepath.Join("/other/vault", "25 Tasks"))).
			To(gomega.BeFalse())
	})
})
