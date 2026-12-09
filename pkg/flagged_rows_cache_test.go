// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flagged-rows page cache", func() {
	ginkgo.It("caches only the byte-pure skip reasons", func() {
		gomega.Expect(FlaggedCacheable("not flagged")).To(gomega.BeTrue())
		gomega.Expect(FlaggedCacheable("status is in_progress")).To(gomega.BeTrue())
		gomega.Expect(FlaggedCacheable("status is <none>")).To(gomega.BeTrue())
		gomega.Expect(FlaggedCacheable("deferred")).To(gomega.BeFalse())
		gomega.Expect(FlaggedCacheable("unreadable page")).To(gomega.BeFalse())
		gomega.Expect(FlaggedCacheable("")).To(gomega.BeFalse())
	})

	ginkgo.It("round-trips entries and discards a wrong version", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "flagged-rows-cache.json")
		entries := map[string]FlaggedCacheEntry{
			"/v/Task.md": {Kind: "task", MTimeNS: 1700000000000000000, Size: 42, Reason: "not flagged"},
		}
		SaveFlaggedCache(path, entries)
		gomega.Expect(LoadFlaggedCache(path)).To(gomega.Equal(entries))

		// A file of another version reads as empty.
		wrong := filepath.Join(dir, "wrong.json")
		gomega.Expect(os.WriteFile(wrong,
			[]byte(`{"version": 99, "entries": {"x": {"k": "task"}}}`), 0o644)).
			To(gomega.Succeed())
		gomega.Expect(LoadFlaggedCache(wrong)).To(gomega.Equal(map[string]FlaggedCacheEntry{}))

		// A missing file reads as empty.
		gomega.Expect(LoadFlaggedCache(filepath.Join(dir, "missing.json"))).
			To(gomega.Equal(map[string]FlaggedCacheEntry{}))
	})
})
