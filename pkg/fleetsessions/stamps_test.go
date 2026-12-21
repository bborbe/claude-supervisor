// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

var _ = ginkgo.Describe("TaskStamps", func() {
	var root, vault, cachePath string

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		vault = filepath.Join(root, "v")
		cachePath = filepath.Join(root, "stamps-cache.tsv")
	})

	cfg := func() fleetsessions.Config {
		return fleetsessions.Config{
			ObsidianDir:     root,
			VaultDirs:       map[string][]string{vault: {"25 Tasks"}},
			StampsCachePath: cachePath,
		}
	}

	ginkgo.It("returns every stamped page in walk order and skips unstamped ones", func() {
		writePage(filepath.Join(vault, "25 Tasks"), "B.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")
		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"---\nstatus: next\n---\n")
		writePage(filepath.Join(vault, "25 Tasks"), "C.md",
			"claude_session_id: 66666666-7777-8888-9999-aaaaaaaaaaaa\n")

		stamps := fleetsessions.TaskStamps(context.Background(), cfg())

		gomega.Expect(stamps).To(gomega.Equal([]fleetsessions.TaskStamp{
			{
				SessionID: "11111111-2222-3333-4444-555555555555",
				Path:      filepath.Join(vault, "25 Tasks", "B.md"),
			},
			{
				SessionID: "66666666-7777-8888-9999-aaaaaaaaaaaa",
				Path:      filepath.Join(vault, "25 Tasks", "C.md"),
			},
		}))
	})

	ginkgo.It("serves an unchanged page from the fingerprint cache without reopening it", func() {
		path := filepath.Join(vault, "25 Tasks", "A.md")
		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")
		info, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		first := fleetsessions.TaskStamps(context.Background(), cfg())
		gomega.Expect(first).To(gomega.HaveLen(1))

		// Rewrite the page with a different stamp of the SAME length and restore its
		// mtime: the (size, mtime) fingerprint is unchanged, so the cache serves the
		// old verdict. This pins the cache's documented blind spot.
		body := "claude_session_id: 99999999-2222-3333-4444-555555555555\n"
		gomega.Expect(len(body)).To(gomega.Equal(len(
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")))
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, info.ModTime(), info.ModTime())).To(gomega.Succeed())

		second := fleetsessions.TaskStamps(context.Background(), cfg())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(second[0].SessionID).To(gomega.Equal("11111111-2222-3333-4444-555555555555"))
	})

	ginkgo.It("re-reads a page whose size or mtime changed", func() {
		path := filepath.Join(vault, "25 Tasks", "A.md")
		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")
		gomega.Expect(fleetsessions.TaskStamps(context.Background(), cfg())).To(gomega.HaveLen(1))

		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"claude_session_id: 99999999-2222-3333-4444-555555555555\nstatus: in_progress\n")
		// Move the mtime forward so the fingerprint changes even at one-second granularity.
		info, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		moved := info.ModTime().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(path, moved, moved)).To(gomega.Succeed())

		stamps := fleetsessions.TaskStamps(context.Background(), cfg())
		gomega.Expect(stamps).To(gomega.HaveLen(1))
		gomega.Expect(stamps[0].SessionID).To(gomega.Equal("99999999-2222-3333-4444-555555555555"))
	})

	ginkgo.It("rebuilds from the pages when the cache file is corrupt", func() {
		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")
		gomega.Expect(os.WriteFile(cachePath, []byte("garbage\nnot a cache\n"), 0o600)).
			To(gomega.Succeed())

		stamps := fleetsessions.TaskStamps(context.Background(), cfg())

		gomega.Expect(stamps).To(gomega.HaveLen(1))
		gomega.Expect(stamps[0].SessionID).To(gomega.Equal("11111111-2222-3333-4444-555555555555"))
	})

	ginkgo.It("drops a vanished page from the cache and the output", func() {
		writePage(filepath.Join(vault, "25 Tasks"), "A.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\n")
		writePage(filepath.Join(vault, "25 Tasks"), "B.md",
			"claude_session_id: 66666666-7777-8888-9999-aaaaaaaaaaaa\n")
		gomega.Expect(fleetsessions.TaskStamps(context.Background(), cfg())).To(gomega.HaveLen(2))

		gomega.Expect(os.Remove(filepath.Join(vault, "25 Tasks", "A.md"))).To(gomega.Succeed())

		stamps := fleetsessions.TaskStamps(context.Background(), cfg())
		gomega.Expect(stamps).To(gomega.HaveLen(1))
		gomega.Expect(stamps[0].SessionID).To(gomega.Equal("66666666-7777-8888-9999-aaaaaaaaaaaa"))

		body, err := os.ReadFile(cachePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(body)).NotTo(gomega.ContainSubstring("A.md"))
	})
})
