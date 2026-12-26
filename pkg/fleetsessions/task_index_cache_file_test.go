// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs live in package fleetsessions (not fleetsessions_test) because the
// fingerprint cache helpers are unexported; they run under TestFleetSessions.
var _ = ginkgo.Describe("task index cache file", func() {
	ginkgo.It("round-trips entries through the file", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "nested", "task-index-cache.tsv")
		entries := map[string]taskIndexCacheEntry{
			"/v/25 Tasks/One.md": {
				Size: 10, ModTime: 1234567890, SessionID: "sess-1", Stamped: true,
				Status: "in_progress", Phase: "execution", OpenBoxes: 2, DeferDate: "2026-12-26",
			},
			"/v/25 Tasks/Two.md": {
				Size: 20, ModTime: 9876543210, Stamped: false,
			},
		}
		saveTaskIndexCache(path, entries)
		got := loadTaskIndexCache(path)
		gomega.Expect(got).To(gomega.HaveLen(2))
		gomega.Expect(got["/v/25 Tasks/One.md"]).To(gomega.Equal(entries["/v/25 Tasks/One.md"]))
		gomega.Expect(got["/v/25 Tasks/Two.md"]).To(gomega.Equal(entries["/v/25 Tasks/Two.md"]))
	})

	ginkgo.It("sanitizes a tab in a state string", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-index-cache.tsv")
		saveTaskIndexCache(path, map[string]taskIndexCacheEntry{
			"/v/25 Tasks/One.md": {Size: 1, ModTime: 2, Stamped: true, Status: "in\tprogress"},
		})
		got := loadTaskIndexCache(path)
		gomega.Expect(got["/v/25 Tasks/One.md"].Status).To(gomega.Equal("in progress"))
	})

	ginkgo.It("ignores a corrupt, foreign or missing file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		bad := filepath.Join(dir, "bad.tsv")
		gomega.Expect(os.WriteFile(
			bad,
			[]byte("fleet-stamps-cache v1\n1\t2\t1\t0\tsess\tstatus\tphase\t\t/v/25 Tasks/One.md\n"),
			0o600,
		)).To(gomega.Succeed())
		gomega.Expect(loadTaskIndexCache(bad)).To(gomega.BeEmpty())

		garbage := filepath.Join(dir, "garbage.tsv")
		gomega.Expect(os.WriteFile(
			garbage,
			[]byte(taskIndexCacheHeader+"\nnot-a-number\tx\ty\n"),
			0o600,
		)).To(gomega.Succeed())
		gomega.Expect(loadTaskIndexCache(garbage)).To(gomega.BeEmpty())

		gomega.Expect(loadTaskIndexCache(filepath.Join(dir, "missing.tsv"))).To(gomega.BeEmpty())
		gomega.Expect(loadTaskIndexCache("")).To(gomega.BeEmpty())
	})

	ginkgo.It("resolves the default path from env, XDG and off", func() {
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "off")
		gomega.Expect(DefaultTaskIndexCachePath()).To(gomega.BeEmpty())

		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "/tmp/custom.tsv")
		gomega.Expect(DefaultTaskIndexCachePath()).To(gomega.Equal("/tmp/custom.tsv"))

		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_TASK_INDEX_CACHE", "")
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "/tmp/xdg")
		gomega.Expect(DefaultTaskIndexCachePath()).To(
			gomega.Equal("/tmp/xdg/claude-supervisor/task-index-cache.tsv"),
		)
	})
})
