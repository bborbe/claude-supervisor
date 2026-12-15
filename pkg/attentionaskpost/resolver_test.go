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

var _ = ginkgo.Describe("SplitFrontmatter", func() {
	ginkgo.It("parses a frontmatter block", func() {
		front, body := attentionaskpost.SplitFrontmatter("---\nstatus: in_progress\ntitle: 'x'\n---\nbody")
		gomega.Expect(front["status"]).To(gomega.Equal("in_progress"))
		gomega.Expect(front["title"]).To(gomega.Equal("x"))
		gomega.Expect(body).To(gomega.Equal("\nbody"))
	})

	ginkgo.It("returns empty map when there is no frontmatter", func() {
		front, body := attentionaskpost.SplitFrontmatter("plain")
		gomega.Expect(front).To(gomega.BeEmpty())
		gomega.Expect(body).To(gomega.Equal("plain"))
	})
})

var _ = ginkgo.Describe("ResolveForSession", func() {
	write := func(path, content string) {
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("returns no-task when the root does not exist", func() {
		result := attentionaskpost.ResolveForSession("sess-1", "/nonexistent-root")
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNoTask))
	})

	ginkgo.It("returns scan-failed when the root exists but has no task directory", func() {
		root := ginkgo.GinkgoT().TempDir()
		result := attentionaskpost.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusScanFailed))
	})

	ginkgo.It("returns no-task when no task matches the session", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(filepath.Join(root, "private-personal", "25 Tasks", "Other.md"),
			"---\nclaude_session_id: other\nstatus: in_progress\n---\nbody\n")
		result := attentionaskpost.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNoTask))
	})

	ginkgo.It("resolves none when the task has no decision mark", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(filepath.Join(root, "private-personal", "25 Tasks", "My Task.md"),
			"---\nclaude_session_id: sess-1\nstatus: in_progress\n---\nbody\n")
		result := attentionaskpost.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNone))
	})

	ginkgo.It("resolves pending when the task carries a decision mark and no record", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(filepath.Join(root, "private-personal", "25 Tasks", "My Task.md"),
			"---\nclaude_session_id: sess-1\nstatus: in_progress\nwide_reach_decision: pending\n---\nbody\n")
		result := attentionaskpost.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusPending))
	})

	ginkgo.It("resolves accepted when a matching record carries the body hash", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(filepath.Join(root, "private-personal", "25 Tasks", "My Task.md"),
			"---\nclaude_session_id: sess-1\nstatus: in_progress\ntask_identifier: tid-1\n---\nbody\n")
		recordText := "---\nrelated_task: tid-1\nacked_revision: " +
			attentionaskpost.BodyHash("---\nrelated_task: tid-1\n---\nrecord body") + "\n---\nrecord body"
		// body_hash is computed over the record's own body; recompute against the
		// exact text we write.
		write(filepath.Join(root, "private-personal", "40 Decisions", "TDR 1.md"), recordText)
		result := attentionaskpost.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusAccepted))
	})
})
