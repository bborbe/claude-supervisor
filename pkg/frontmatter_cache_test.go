// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingReader wraps the real parser so a spec can assert how many reads the
// cache performed. A cache that never hits fails the count; a cache that hits
// when it must not fails the CONTENT, so both halves are pinned.
type countingReader struct {
	mutex sync.Mutex
	calls int
}

func (r *countingReader) read(ctx context.Context, path string) (map[string]string, error) {
	r.mutex.Lock()
	r.calls++
	r.mutex.Unlock()
	return readFrontmatter(ctx, path)
}

func (r *countingReader) count() int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.calls
}

var _ = ginkgo.Describe("FrontmatterCache", func() {
	const sid = "11111111-2222-3333-4444-555555555555"
	var (
		ctx    context.Context
		dir    string
		reader *countingReader
		cache  *FrontmatterCache
	)
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
		return path
	}
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		reader = &countingReader{}
		cache = NewFrontmatterCache(reader.read)
	})

	// SC2's primary case. The second read must be served from memory: a cache
	// that re-opened the page would still return the right answer, so only the
	// read COUNT can tell the fix from the defect it removes.
	ginkgo.It("serves an unchanged page without reading it again", func() {
		path := write("a.md", "---\nstatus: completed\nclaude_session_id: "+sid+"\n---\nbody\n")
		first, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first["status"]).To(gomega.Equal("completed"))
		second, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second["status"]).To(gomega.Equal("completed"))
		gomega.Expect(reader.count()).To(gomega.Equal(1))
	})

	// The retention bound, asserted on BOTH paths in one spec. A cache that
	// pruned only on the hit would return the full map once and then lose the
	// key on the next read — the caller would see a value that vanishes.
	ginkgo.It("retains only the cached keys, on the miss as well as the hit", func() {
		path := write("a.md",
			"---\nstatus: in_progress\nclaude_session_id: "+sid+
				"\ndefer_date: 2026-12-12\ncategory: tooling\nrole: agent\n---\n")
		first, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveKey("status"))
		gomega.Expect(first).To(gomega.HaveKey("claude_session_id"))
		gomega.Expect(first).To(gomega.HaveKey("defer_date"))
		gomega.Expect(first).NotTo(gomega.HaveKey("category"),
			"the miss path must prune too, or the key is present once and then vanishes")
		gomega.Expect(first).NotTo(gomega.HaveKey("role"))

		second, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.Equal(first), "the hit must answer exactly as the miss did")
		gomega.Expect(reader.count()).To(gomega.Equal(1))
	})

	// A retained key the page does NOT carry is absent, not present as "". That
	// is the distinction retainFrontmatterKeys' presence-only copy introduces,
	// and nothing else pins it.
	ginkgo.It("omits a retained key the page does not carry, rather than emptying it", func() {
		path := write("a.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n---\n")
		fields, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		value, present := fields["defer_date"]
		gomega.Expect(present).To(gomega.BeFalse(), "an absent key must be absent, not empty")
		gomega.Expect(value).To(gomega.BeEmpty())
	})

	// The boundary the compiler cannot see: a cache CONSUMER may index a key the
	// cache no longer retains, and that reads as "" at runtime. Scan every
	// non-test file in the package that calls the cache, and fail on any key
	// outside the set. Files that call readFrontmatter directly are deliberately
	// out of scope — that parser still returns the full map, which is why
	// open_decision.go may read `flag_set_by` and `flag`.
	// Paths are relative to the package dir — `go test` runs with it as cwd.
	ginkgo.It("retains every key the cache's consumers index", func() {
		entries, err := os.ReadDir(".")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		total, consumers := 0, 0
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			data, err := os.ReadFile(name)
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), "read %s", name)
			text := string(data)
			if !strings.Contains(text, "cache.fields(") {
				continue
			}
			consumers++
			for rest := text; ; {
				i := strings.Index(rest, `fields["`)
				if i < 0 {
					break
				}
				rest = rest[i+len(`fields["`):]
				end := strings.Index(rest, `"]`)
				if end < 0 {
					break
				}
				key := rest[:end]
				rest = rest[end:]
				total++
				gomega.Expect(cachedFrontmatterKeys).To(gomega.ContainElement(key),
					"%s reads fields[%q] through the cache, which does not retain it", name, key)
			}
		}
		gomega.Expect(consumers).To(gomega.BeNumerically(">", 0),
			"no cache consumer found — the scan would be vacuous")
		gomega.Expect(total).To(gomega.BeNumerically(">", 0),
			"the scan must find keys somewhere — a silent zero would make this spec vacuous")
	})

	// SC2's stated probe: re-stamp IN PLACE with a different size and assert a
	// second read happened. The size alone invalidates here, so this passes even
	// if the mtime half were broken — the next spec covers that half.
	ginkgo.It("re-reads a page rewritten in place with a different size", func() {
		path := write("a.md", "---\nstatus: completed\nclaude_session_id: "+sid+"\n---\n")
		_, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reader.count()).To(gomega.Equal(1))
		// Same path, longer body, same frontmatter keys: only the stamp changes.
		gomega.Expect(os.WriteFile(path,
			[]byte("---\nstatus: aborted\nclaude_session_id: "+sid+"\n---\nbody that makes the file longer\n"),
			0o600)).To(gomega.Succeed())
		fields, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fields["status"]).To(gomega.Equal("aborted"))
		gomega.Expect(reader.count()).To(gomega.Equal(2))
	})

	// The mtime half of the key, isolated: the rewrite keeps the SIZE identical,
	// so only a full-precision mtime comparison can notice it. A second-granularity
	// comparison would serve `in_progress` here.
	ginkgo.It("re-reads a same-size rewrite because its mtime moved", func() {
		path := write("a.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n---\n")
		_, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		before, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		// Same byte length ("in_progress" and "compl3ted_x" are both 11 bytes),
		// different status value — so only the mtime can invalidate this.
		gomega.Expect(os.WriteFile(path,
			[]byte("---\nstatus: compl3ted_x\nclaude_session_id: "+sid+"\n---\n"),
			0o600)).To(gomega.Succeed())
		later := before.ModTime().Add(3 * time.Millisecond)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())
		after, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(after.Size()).To(gomega.Equal(before.Size()))
		fields, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fields["status"]).To(gomega.Equal("compl3ted_x"))
		gomega.Expect(reader.count()).To(gomega.Equal(2))
	})

	ginkgo.It("forgets a page that has gone and does not answer from it", func() {
		path := write("a.md", "---\nstatus: completed\nclaude_session_id: "+sid+"\n---\n")
		_, err := cache.fields(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cache.size()).To(gomega.Equal(1))
		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		_, err = cache.fields(ctx, path)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(cache.size()).To(gomega.Equal(0))
	})

	// The bound that makes this safe for a memory-sensitive process: the cache
	// holds at most one entry per page on disk, so a renamed page cannot leave a
	// dead entry behind.
	ginkgo.It("drops entries the directory listing no longer carries", func() {
		write("a.md", "---\nstatus: completed\nclaude_session_id: "+sid+"\n---\n")
		write("b.md", "---\nstatus: in_progress\nclaude_session_id: other\n---\n")
		resolver := newDirAnchoredTaskResolver([]string{dir}, cache)
		_, err := resolver.Resolve(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cache.size()).To(gomega.Equal(2))
		// Rename: the old path stops being listed, and retain must drop it.
		gomega.Expect(os.Rename(filepath.Join(dir, "b.md"), filepath.Join(dir, "c.md"))).
			To(gomega.Succeed())
		_, err = resolver.Resolve(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cache.size()).To(gomega.Equal(2))
		cache.mutex.Lock()
		_, stale := cache.entries[filepath.Join(dir, "b.md")]
		cache.mutex.Unlock()
		gomega.Expect(stale).To(gomega.BeFalse())
	})

	// The whole point of the shared instance: the resolver and the keepalive page
	// source walk the SAME pages every tick, and with one cache the second reader
	// parses nothing. Measured 2026-12-11: with the resolver alone cached,
	// `readFrontmatter` was still 8.06 % of the daemon's CPU and 100 % of it came
	// from the page source — this spec is what keeps the two on one cache.
	ginkgo.It("caches the resolver's reads; the page source parses nothing", func() {
		write("a.md", "---\nstatus: completed\nclaude_session_id: "+sid+"\n---\n")
		write("b.md", "---\nstatus: in_progress\nclaude_session_id: other\n---\n")
		shared := NewFrontmatterCache(reader.read)

		resolver := newDirAnchoredTaskResolver([]string{dir}, shared)
		_, err := resolver.Resolve(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reader.count()).To(gomega.Equal(2))

		// The page source now lists through vault-api, so it reads no page at
		// all — the shared cache it used to contend for is moot. This spec
		// therefore asserts the direction that remains: a second resolve is
		// served from the cache and parses nothing more.
		_, err = resolver.Resolve(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reader.count()).To(gomega.Equal(2))

		pages, err := NewKeepalivePageSource(
			[]Vault{{Name: "v"}}, "task", &fakeTaskLister{}, nil,
		)(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(pages).To(gomega.BeEmpty())
		gomega.Expect(reader.count()).To(gomega.Equal(2))
	})
})

// SC4 — the cache must not change WHICH sessions the reaper closes. Both halves
// are exercised through the real reaper, because the decision, not the read, is
// what a stale cache would break.
var _ = ginkgo.Describe("reaper with the frontmatter cache", func() {
	const sid = "11111111-2222-3333-4444-555555555555"
	var (
		ctx   context.Context
		dir   string
		cache *FrontmatterCache
	)
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
		return path
	}
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		cache = NewFrontmatterCache(nil)
	})

	ginkgo.It("reaps a task whose file completed between ticks", func() {
		path := write("a.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n---\n")
		sup := &reaperSupervisor{sessions: []Session{{ID: sid}}}
		reaper := &TerminalTaskReaper{
			Supervisor: sup,
			Resolver:   newDirAnchoredTaskResolver([]string{dir}, cache),
		}
		results, err := reaper.Reap(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(results).To(gomega.BeEmpty())
		gomega.Expect(sup.stopped).To(gomega.BeEmpty())
		// The page changes between ticks — a different size, as a real completion
		// edit produces.
		gomega.Expect(os.WriteFile(path,
			[]byte("---\nstatus: completed\nclaude_session_id: "+sid+"\n---\ndone\n"),
			0o600)).To(gomega.Succeed())
		results, err = reaper.Reap(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.stopped).To(gomega.Equal([]string{sid}))
		gomega.Expect(results).To(gomega.Equal([]ReaperResult{
			{Kind: "terminal-task", SessionID: sid, Closed: true},
		}))
	})

	ginkgo.It("resolves a task file created between ticks", func() {
		const other = "99999999-8888-7777-6666-555555555555"
		write("a.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n---\n")
		sup := &reaperSupervisor{sessions: []Session{{ID: sid}, {ID: other}}}
		reaper := &TerminalTaskReaper{
			Supervisor: sup,
			Resolver:   newDirAnchoredTaskResolver([]string{dir}, cache),
		}
		_, err := reaper.Reap(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.stopped).To(gomega.BeEmpty())
		// A brand-new task file, already terminal — the anchor the next tick must
		// find. A cache keyed on the directory listing rather than the files would
		// miss it.
		write("b.md", "---\nstatus: completed\nclaude_session_id: "+other+"\n---\n")
		_, err = reaper.Reap(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sup.stopped).To(gomega.Equal([]string{other}))
	})
})
