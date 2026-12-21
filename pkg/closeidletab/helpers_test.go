// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeidletab

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

var _ = ginkgo.Describe("isHelper", func() {
	ginkgo.DescribeTable("matches the Python is_helper predicate",
		func(args string, want bool) {
			gomega.Expect(isHelper(args)).To(gomega.Equal(want))
		},
		ginkgo.Entry("an MCP package on uvx", "uvx mcp-obsidian", true),
		ginkgo.Entry("an MCP package on node", "node mcp-server-filesystem", true),
		ginkgo.Entry("playwright MCP", "npx @playwright/mcp", true),
		ginkgo.Entry("modelcontextprotocol server", "node @modelcontextprotocol/server-filesystem", true),
		ginkgo.Entry("the supervisor MCP server", "bun run --cwd /x/claude-supervisor/server server.mjs", true),
		ginkgo.Entry("a bare gopls", "gopls", true),
		ginkgo.Entry("a gopls with arguments is a watcher", "gopls check ./...", false),
		ginkgo.Entry("an --mcp-stdio child", "claude --mcp-stdio", true),
		ginkgo.Entry("a backgrounded script named mcp-*", "node scripts/mcp-watch.js", false),
		ginkgo.Entry("a backgrounded shell command", "bash -c 'uvx foo'", false),
		ginkgo.Entry("an unrelated child", "sleep 30", false),
		ginkgo.Entry("empty args", "", false),
	)
})

var _ = ginkgo.Describe("idleSeconds", func() {
	now := time.Unix(2000, 0)
	ginkgo.It("reads statusUpdatedAt as epoch milliseconds", func() {
		seconds, ok := idleSeconds(map[string]any{"statusUpdatedAt": float64(1_000_000)}, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(seconds).To(gomega.Equal(1000.0))
	})
	ginkgo.It("falls back to updatedAt", func() {
		seconds, ok := idleSeconds(map[string]any{"updatedAt": float64(1_500_000)}, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(seconds).To(gomega.Equal(500.0))
	})
	ginkgo.It("reports no stamp as not ageable", func() {
		_, ok := idleSeconds(map[string]any{}, now)
		gomega.Expect(ok).To(gomega.BeFalse())
	})
	ginkgo.It("clamps a future stamp to zero", func() {
		seconds, ok := idleSeconds(map[string]any{"statusUpdatedAt": float64(9_000_000)}, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(seconds).To(gomega.Equal(0.0))
	})
})

var _ = ginkgo.Describe("resolveOwnedTarget", func() {
	record := func(path string, sid string, pid int) sessionidentity.Record {
		return sessionidentity.Record{
			Path: path,
			Data: map[string]any{"sessionId": sid, "pid": float64(pid)},
		}
	}
	// noParent stubs the process-tree walk so the test never reads the live
	// process table.
	noParent := func(context.Context, int) int { return 0 }
	ginkgo.It("resolves to the only live claimant with a note", func() {
		rec, ambiguous, note := resolveOwnedTarget(
			context.Background(),
			[]sessionidentity.Record{
				record("/r/100.json", "sid", 100),
				record("/r/200.json", "sid", 200),
			}, "sid", func(pid int) bool { return pid == 200 }, noParent)
		gomega.Expect(ambiguous).To(gomega.BeNil())
		gomega.Expect(rec).NotTo(gomega.BeNil())
		gomega.Expect(rec.Path).To(gomega.Equal("/r/200.json"))
		gomega.Expect(note).To(gomega.ContainSubstring("resolved to the only live pid 200 (200.json)"))
	})
	ginkgo.It("refuses ambiguous when several unrelated claimants are live", func() {
		rec, ambiguous, _ := resolveOwnedTarget(
			context.Background(),
			[]sessionidentity.Record{
				record("/r/100.json", "sid", 100),
				record("/r/200.json", "sid", 200),
			}, "sid", func(pid int) bool { return true }, noParent)
		gomega.Expect(rec).To(gomega.BeNil())
		gomega.Expect(ambiguous).To(gomega.HaveLen(2))
	})
	ginkgo.It("resolves to the descendant claimant when the parent chain proves it", func() {
		rec, ambiguous, note := resolveOwnedTarget(
			context.Background(),
			[]sessionidentity.Record{
				record("/r/100.json", "sid", 100),
				record("/r/200.json", "sid", 200),
			}, "sid", func(pid int) bool { return true },
			func(_ context.Context, pid int) int {
				if pid == 200 {
					return 100
				}
				return 0
			})
		gomega.Expect(ambiguous).To(gomega.BeNil())
		gomega.Expect(rec).NotTo(gomega.BeNil())
		gomega.Expect(rec.Path).To(gomega.Equal("/r/200.json"))
		gomega.Expect(note).To(gomega.ContainSubstring("resolved to the descendant pid 200 (200.json)"))
	})
	ginkgo.It("reports absent when no record claims the session", func() {
		rec, ambiguous, note := resolveOwnedTarget(
			context.Background(),
			[]sessionidentity.Record{
				record("/r/100.json", "other", 100),
			}, "sid", func(pid int) bool { return true }, noParent)
		gomega.Expect(rec).To(gomega.BeNil())
		gomega.Expect(ambiguous).To(gomega.BeNil())
		gomega.Expect(note).To(gomega.Equal(""))
	})
})

var _ = ginkgo.Describe("globEscape", func() {
	ginkgo.It("leaves a plain session id untouched", func() {
		gomega.Expect(globEscape("0af55177-6d5e-4a1f-9c1b-2f7b1e3c9d10")).
			To(gomega.Equal("0af55177-6d5e-4a1f-9c1b-2f7b1e3c9d10"))
	})
	ginkgo.It("quotes every glob metacharacter", func() {
		gomega.Expect(globEscape(`a*b?c[d]\e`)).To(gomega.Equal(`a\*b\?c\[d\]\\e`))
	})
})
