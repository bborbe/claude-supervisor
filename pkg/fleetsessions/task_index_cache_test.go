// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

var _ = ginkgo.Describe("TaskIndexCache", func() {
	const sid = "589ae29d-8ae3-4007-9c0b-65f11ff3355d"

	newConfig := func(root string) fleetsessions.Config {
		return fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs: map[string][]string{
				filepath.Join(root, "private-personal"): {"25 Tasks"},
			},
		}
	}

	ginkgo.It("returns the same index while the pages are unchanged", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
phase: execution
claude_session_id: `+sid+`
---
`)

		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		first := cache.Index(context.Background(), cfg)
		second := cache.Index(context.Background(), cfg)

		gomega.Expect(first.Meta[sid].Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(second.Meta[sid].Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(second.Meta[sid].Status).To(gomega.Equal("in_progress"))
	})

	ginkgo.It("rebuilds when a page is added", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Title).To(gomega.Equal("Ship the Thing"))

		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Second Page.md", `---
status: next
claude_session_id: 11111111-2222-3333-4444-555555555555
---
`)
		index := cache.Index(context.Background(), cfg)
		gomega.Expect(index.Meta["11111111-2222-3333-4444-555555555555"].Title).To(gomega.Equal("Second Page"))
	})

	ginkgo.It("rebuilds when a page is written", func() {
		root := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(root, "private-personal", "25 Tasks", "Ship the Thing.md")
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("next"))

		gomega.Expect(os.WriteFile(page, []byte(`---
status: in_progress
claude_session_id: `+sid+`
---
`), 0o600)).To(gomega.Succeed())
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("in_progress"))
	})

	ginkgo.It("rebuilds when a page is removed", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Title).To(gomega.Equal("Ship the Thing"))

		gomega.Expect(os.Remove(filepath.Join(dir, "Ship the Thing.md"))).To(gomega.Succeed())
		index := cache.Index(context.Background(), cfg)
		_, found := index.Meta[sid]
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("returns an empty index when the context is already canceled", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		index := cache.Index(ctx, newConfig(root))
		gomega.Expect(index.Meta).To(gomega.BeEmpty())
	})

	ginkgo.It("serves concurrent callers the same index", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		const callers = 8
		results := make([]fleetsessions.Index, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i] = cache.Index(context.Background(), cfg)
			}(i)
		}
		wg.Wait()
		for _, index := range results {
			gomega.Expect(index.Meta[sid].Title).To(gomega.Equal("Ship the Thing"))
		}
	})

	ginkgo.It("keeps the readable vaults when one vault is unreadable", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		locked := filepath.Join(root, "private-broken", "25 Tasks")
		writePage(locked, "Hidden Page.md", `---
status: next
claude_session_id: 11111111-2222-3333-4444-555555555555
---
`)
		gomega.Expect(os.Chmod(locked, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(locked, 0o750) })

		cache := fleetsessions.NewTaskIndexCache()
		cfg := fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs: map[string][]string{
				filepath.Join(root, "private-personal"): {"25 Tasks"},
				filepath.Join(root, "private-broken"):   {"25 Tasks"},
			},
		}
		index := cache.Index(context.Background(), cfg)
		gomega.Expect(index.Meta[sid].Title).To(gomega.Equal("Ship the Thing"))
	})

	ginkgo.It("follows a symlinked page to the file readStamped opens", func() {
		root := ginkgo.GinkgoT().TempDir()
		target := filepath.Join(root, "target.md")
		gomega.Expect(os.WriteFile(target, []byte(`---
status: next
claude_session_id: `+sid+`
---
`), 0o600)).To(gomega.Succeed())
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(target, filepath.Join(dir, "Ship the Thing.md"))).To(gomega.Succeed())

		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("next"))

		gomega.Expect(os.WriteFile(target, []byte(`---
status: in_progress
claude_session_id: `+sid+`
---
`), 0o600)).To(gomega.Succeed())
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("in_progress"))
	})

	ginkgo.It("reuses an unchanged page without rereading it", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		writePage(dir, "Second Page.md", `---
status: next
claude_session_id: 11111111-2222-3333-4444-555555555555
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("in_progress"))

		// Make the second page unreadable while its stat stays unchanged: a cached
		// refresh must reuse the entry without opening it again.
		second := filepath.Join(dir, "Second Page.md")
		gomega.Expect(os.Chmod(second, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(second, 0o600) })

		index := cache.Index(context.Background(), cfg)
		gomega.Expect(index.Meta["11111111-2222-3333-4444-555555555555"].Status).To(gomega.Equal("next"))
	})

	ginkgo.It("counts a rebuild only when the pages change", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		_ = cache.Index(context.Background(), cfg)
		_ = cache.Index(context.Background(), cfg)
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(1)))

		writePage(dir, "Second Page.md", `---
status: next
claude_session_id: 11111111-2222-3333-4444-555555555555
---
`)
		_ = cache.Index(context.Background(), cfg)
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(2)))
	})

	ginkgo.It("keeps the cached index when a later call is canceled", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("in_progress"))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		gomega.Expect(cache.Index(ctx, cfg).Meta).To(gomega.BeEmpty())

		// The canceled call must not clear the cached generation or force a rebuild.
		gomega.Expect(cache.Index(context.Background(), cfg).Meta[sid].Status).To(gomega.Equal("in_progress"))
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(1)))
	})

	ginkgo.It("keeps walk order when pages share a session id", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "A Page.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		writePage(dir, "B Page.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cache := fleetsessions.NewTaskIndexCache()
		index := cache.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta[sid].Title).To(gomega.Equal("A Page"))
		gomega.Expect(index.Meta[sid].Status).To(gomega.Equal("in_progress"))
		gomega.Expect(index.Titles[sid]).To(gomega.Equal([]string{"A Page", "B Page"}))
	})

	ginkgo.It("reads every changed page when several change at once", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		ids := []string{
			"11111111-2222-3333-4444-555555555551",
			"11111111-2222-3333-4444-555555555552",
			"11111111-2222-3333-4444-555555555553",
		}
		for i, id := range ids {
			writePage(dir, "Page "+string(rune('A'+i))+".md", `---
status: next
claude_session_id: `+id+`
---
`)
		}
		cache := fleetsessions.NewTaskIndexCache()
		cfg := newConfig(root)
		first := cache.Index(context.Background(), cfg)
		for _, id := range ids {
			gomega.Expect(first.Meta[id].Status).To(gomega.Equal("next"))
		}

		for i, id := range ids {
			writePage(dir, "Page "+string(rune('A'+i))+".md", `---
status: in_progress
claude_session_id: `+id+`
---
`)
		}
		second := cache.Index(context.Background(), cfg)
		for _, id := range ids {
			gomega.Expect(second.Meta[id].Status).To(gomega.Equal("in_progress"))
		}
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(2)))
	})
})

var _ = ginkgo.Describe("TaskIndexCache.TaskOf: the shared snapshot fast path", func() {
	const sid = "589ae29d-8ae3-4007-9c0b-65f11ff3355d"

	newConfig := func(root string) fleetsessions.Config {
		return fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs: map[string][]string{
				filepath.Join(root, "private-personal"): {"25 Tasks"},
			},
		}
	}

	ginkgo.It("answers from the shared snapshot without walking the page directories", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{
				Title: "Ship the Thing", Status: "in_progress", Vault: "private-personal",
				Path: "25 Tasks/Ship the Thing.md", SessionID: sid,
			}},
		}, nil, time.Now().Add(time.Second))

		walks := 0
		cfg := newConfig(root)
		cfg.ReadVaultDirs = func(context.Context) map[string][]string {
			walks++
			return cfg.VaultDirs
		}
		cache := fleetsessions.NewTaskIndexCache()
		cache.Shared = shared
		cache.Config = cfg

		task, ok := cache.TaskOf(context.Background(), sid)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(task.Path).To(gomega.Equal(
			filepath.Join(root, "private-personal", "25 Tasks", "Ship the Thing.md"),
		))
		gomega.Expect(walks).To(gomega.Equal(0))
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(0)))
	})

	ginkgo.It("verifies a page changed after the snapshot read without walking the vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{
				Title: "Stale Title", Status: "next", Vault: "private-personal",
				Path: "25 Tasks/Ship the Thing.md", SessionID: sid,
			}},
		}, nil, time.Now().Add(-time.Minute))

		walks := 0
		cfg := newConfig(root)
		cfg.ReadVaultDirs = func(context.Context) map[string][]string {
			walks++
			return cfg.VaultDirs
		}
		cache := fleetsessions.NewTaskIndexCache()
		cache.Shared = shared
		cache.Config = cfg

		task, ok := cache.TaskOf(context.Background(), sid)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(task.Path).To(gomega.Equal(
			filepath.Join(root, "private-personal", "25 Tasks", "Ship the Thing.md"),
		))
		gomega.Expect(walks).To(gomega.Equal(0))
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(0)))
	})

	ginkgo.It("falls back to the walk when the changed page no longer carries the session", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: 11111111-2222-3333-4444-555555555555
---
`)
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{
				Title: "Ship the Thing", Status: "in_progress", Vault: "private-personal",
				Path: "25 Tasks/Ship the Thing.md", SessionID: sid,
			}},
		}, nil, time.Now().Add(-time.Minute))

		cache := fleetsessions.NewTaskIndexCache()
		cache.Shared = shared
		cache.Config = newConfig(root)

		_, ok := cache.TaskOf(context.Background(), sid)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(1)))
	})

	ginkgo.It("falls back to the walk when the snapshot does not hold the session", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{Title: "Other", Vault: "private-personal", Path: "25 Tasks/Other.md"}},
		}, nil, time.Now().Add(time.Second))

		cache := fleetsessions.NewTaskIndexCache()
		cache.Shared = shared
		cache.Config = newConfig(root)

		task, ok := cache.TaskOf(context.Background(), sid)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(1)))
	})

	ginkgo.It("falls back to the walk when two task rows claim the session", func() {
		root := ginkgo.GinkgoT().TempDir()
		writePage(filepath.Join(root, "private-personal", "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
claude_session_id: `+sid+`
---
`)
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {
				{Title: "A", Vault: "private-personal", Path: "25 Tasks/A.md", SessionID: sid},
				{Title: "B", Vault: "private-personal", Path: "25 Tasks/B.md", SessionID: sid},
			},
		}, nil, time.Now().Add(time.Second))

		cache := fleetsessions.NewTaskIndexCache()
		cache.Shared = shared
		cache.Config = newConfig(root)

		task, ok := cache.TaskOf(context.Background(), sid)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(cache.Rebuilds()).To(gomega.Equal(int64(1)))
	})
})

var _ = ginkgo.Describe("TaskIndexCache persisted fingerprint cache", func() {
	const sid = "589ae29d-8ae3-4007-9c0b-65f11ff3355d"

	newConfig := func(root string) fleetsessions.Config {
		return fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs: map[string][]string{
				filepath.Join(root, "private-personal"): {"25 Tasks"},
			},
		}
	}

	pageBody := `---
status: in_progress
phase: execution
defer_date: "2026-12-26"
claude_session_id: ` + sid + `
---
# Body
- [ ] one
- [x] two
- [ ] three
`

	ginkgo.It("seeds a cold rebuild from the persisted cache without opening an unchanged page", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", pageBody)
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-index-cache.tsv")

		first := fleetsessions.NewTaskIndexCache()
		first.IndexCachePath = cachePath
		built := first.Index(context.Background(), newConfig(root))
		gomega.Expect(built.Meta[sid].Status).To(gomega.Equal("in_progress"))

		// Make the page unreadable while its stat stays unchanged: a cold cache
		// seeded from the persisted file must answer without opening it.
		page := filepath.Join(dir, "Ship the Thing.md")
		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(page, 0o600) })

		second := fleetsessions.NewTaskIndexCache()
		second.IndexCachePath = cachePath
		index := second.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta).To(gomega.HaveKey(sid))
		gomega.Expect(index.Meta[sid].Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(index.Meta[sid].Status).To(gomega.Equal("in_progress"))
		gomega.Expect(index.Meta[sid].Phase).To(gomega.Equal("execution"))
		gomega.Expect(index.Meta[sid].OpenBoxes).To(gomega.Equal(2))
		gomega.Expect(index.Meta[sid].DeferDate).To(gomega.Equal("2026-12-26"))
		gomega.Expect(index.Titles[sid]).To(gomega.Equal([]string{"Ship the Thing"}))
		gomega.Expect(index.TitleStampedIn("Ship the Thing", dir)).To(gomega.BeTrue())
	})

	ginkgo.It("rereads a page whose size changed since the persisted cache was written", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-index-cache.tsv")
		first := fleetsessions.NewTaskIndexCache()
		first.IndexCachePath = cachePath
		gomega.Expect(first.Index(context.Background(), newConfig(root)).Meta[sid].Status).To(gomega.Equal("next"))

		writePage(dir, "Ship the Thing.md", `---
status: in_progress
phase: execution
claude_session_id: `+sid+`
---
`)
		second := fleetsessions.NewTaskIndexCache()
		second.IndexCachePath = cachePath
		index := second.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta[sid].Status).To(gomega.Equal("in_progress"))
		gomega.Expect(index.Meta[sid].Phase).To(gomega.Equal("execution"))
	})

	ginkgo.It("does not persist a page that could not be read", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", pageBody)
		page := filepath.Join(dir, "Ship the Thing.md")
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-index-cache.tsv")
		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(page, 0o600) })

		first := fleetsessions.NewTaskIndexCache()
		first.IndexCachePath = cachePath
		_, failure := first.IndexChecked(context.Background(), newConfig(root))
		gomega.Expect(failure).NotTo(gomega.BeEmpty())

		gomega.Expect(os.Chmod(page, 0o600)).To(gomega.Succeed())
		second := fleetsessions.NewTaskIndexCache()
		second.IndexCachePath = cachePath
		index := second.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta).To(gomega.HaveKey(sid))
	})

	ginkgo.It("keeps the cache in memory only when no path is set", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", pageBody)
		page := filepath.Join(dir, "Ship the Thing.md")
		first := fleetsessions.NewTaskIndexCache()
		gomega.Expect(first.Index(context.Background(), newConfig(root)).Meta).To(gomega.HaveKey(sid))

		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(page, 0o600) })
		second := fleetsessions.NewTaskIndexCache()
		index := second.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta).NotTo(gomega.HaveKey(sid))
	})

	ginkgo.It("rereads a page rewritten to the same size when its mtime moved", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", `---
status: next
claude_session_id: `+sid+`
---
`)
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-index-cache.tsv")
		first := fleetsessions.NewTaskIndexCache()
		first.IndexCachePath = cachePath
		gomega.Expect(first.Index(context.Background(), newConfig(root)).Meta[sid].Status).To(gomega.Equal("next"))

		// Same byte length ("next" and "done" are both 4), distinct mtime: only the
		// mtime half of the fingerprint can see this change.
		page := filepath.Join(dir, "Ship the Thing.md")
		writePage(dir, "Ship the Thing.md", `---
status: done
claude_session_id: `+sid+`
---
`)
		info, err := os.Stat(page)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.Chtimes(page, info.ModTime(), info.ModTime().Add(2*time.Second))).To(gomega.Succeed())

		second := fleetsessions.NewTaskIndexCache()
		second.IndexCachePath = cachePath
		gomega.Expect(second.Index(context.Background(), newConfig(root)).Meta[sid].Status).To(gomega.Equal("done"))
	})

	ginkgo.It("degrades to memory only when the cache path is unwritable", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "private-personal", "25 Tasks")
		writePage(dir, "Ship the Thing.md", pageBody)
		blocker := filepath.Join(ginkgo.GinkgoT().TempDir(), "not-a-dir")
		gomega.Expect(os.WriteFile(blocker, []byte("x"), 0o600)).To(gomega.Succeed())

		cache := fleetsessions.NewTaskIndexCache()
		cache.IndexCachePath = filepath.Join(blocker, "task-index-cache.tsv")
		index := cache.Index(context.Background(), newConfig(root))
		gomega.Expect(index.Meta).To(gomega.HaveKey(sid))
		gomega.Expect(index.Meta[sid].Status).To(gomega.Equal("in_progress"))
	})
})
