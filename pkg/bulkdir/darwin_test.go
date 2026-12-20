// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package bulkdir

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func mustMkdir(path string) {
	gomega.Expect(os.MkdirAll(path, 0o750)).To(gomega.Succeed())
}

func mustWrite(path, body string) {
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
}

// buildDirFixture creates a directory with a regular file, a non-page, a
// directory and a symlink pointing at a target outside the directory.
func buildDirFixture() string {
	root := ginkgo.GinkgoT().TempDir()
	pages := filepath.Join(root, "feed")
	mustMkdir(filepath.Join(pages, "sub.md"))
	mustWrite(filepath.Join(pages, "a.md"), "one")
	mustWrite(filepath.Join(pages, "b.txt"), "two")
	target := filepath.Join(root, "target.md")
	mustWrite(target, "target")
	gomega.Expect(os.Symlink(target, filepath.Join(pages, "link.md"))).To(gomega.Succeed())
	return pages
}

var _ = ginkgo.Describe("bulkScanDirPlatform", func() {
	ginkgo.It("reads names, types and sizes of a directory", func() {
		dir := buildDirFixture()
		entries, err := bulkScanDirPlatform(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(4))
		byName := map[string]Entry{}
		for _, entry := range entries {
			byName[entry.Name] = entry
		}
		gomega.Expect(byName["a.md"].Size).To(gomega.Equal(int64(3)))
		gomega.Expect(byName["a.md"].IsRegular).To(gomega.BeTrue())
		gomega.Expect(byName["sub.md"].IsDir).To(gomega.BeTrue())
		// The symlink is not a regular file; the fallback resolves its target
		// size through the per-entry stat the caller performs.
		gomega.Expect(byName["link.md"].IsRegular).To(gomega.BeFalse())
	})

	ginkgo.It("matches the per-entry fallback for the regular entries", func() {
		dir := buildDirFixture()
		bulk, err := bulkScanDirPlatform(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fallback := statDir(context.Background(), dir)
		// The kernel may report a symlink's own data length where lstat reports
		// the target path length, so the symlink is compared by type only.
		withoutLink := func(entries []Entry) []Entry {
			out := make([]Entry, 0, len(entries))
			for _, entry := range entries {
				if entry.Name == "link.md" {
					continue
				}
				out = append(out, entry)
			}
			return out
		}
		gomega.Expect(withoutLink(bulk)).To(gomega.Equal(withoutLink(fallback)))
	})

	ginkgo.It("returns an error for a missing directory", func() {
		_, err := bulkScanDirPlatform(
			context.Background(), filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"),
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("stops with the context error when the context is already cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := bulkScanDirPlatform(ctx, ginkgo.GinkgoT().TempDir())
		gomega.Expect(errors.Is(err, context.Canceled)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("ScanDir", func() {
	ginkgo.It("falls back to the per-entry path when the bulk scan fails", func() {
		dir := buildDirFixture()
		original := bulkScanDir
		bulkScanDir = func(context.Context, string) ([]Entry, error) {
			return nil, errors.New("forced fallback")
		}
		defer func() { bulkScanDir = original }()
		entries, err := ScanDir(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.Equal(statDir(context.Background(), dir)))
	})
})
