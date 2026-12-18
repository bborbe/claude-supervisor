// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("ReclassifyIdle", func() {
	closer := func(text string) func(fleetboard.FeedRecord) string {
		return func(fleetboard.FeedRecord) string { return text }
	}
	noPost := func(string) string { return "" }

	ginkgo.It("leaves a non-idle record untouched", func() {
		rec := fleetboard.FeedRecord{SessionID: "s1", Kind: "permission"}
		got := fleetboard.ReclassifyIdle(rec, closer("approve: x"), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("permission"))
	})

	ginkgo.It("leaves an idle record whose closer is absent, nothing or parked", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		for _, text := range []string{"", "nothing", "later (on CI green): merge"} {
			got := fleetboard.ReclassifyIdle(idle, closer(text), noPost)
			gomega.Expect(got.Kind).To(gomega.Equal("idle"), "closer %q", text)
		}
	})

	ginkgo.It("leaves an idle record whose ask was already posted", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("approve: rm"), func(string) string { return "approve: rm" })
		gomega.Expect(got.Kind).To(gomega.Equal("idle"))
	})

	ginkgo.It("promotes an idle record with a new ask to a question", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("approve: rm -rf build"), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("question"))
		gomega.Expect(got.Detail).To(gomega.Equal("approve: rm -rf build"))
	})

	ginkgo.It("normalizes the closer before the nothing and echo tests", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("   nothing   "), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("idle"), "whitespace-padded nothing stays idle")

		got = fleetboard.ReclassifyIdle(idle, closer("  approve: rm  "), func(string) string { return "approve: rm" })
		gomega.Expect(got.Kind).To(gomega.Equal("idle"), "padded echo of the posted closer stays idle")
	})
})

var _ = ginkgo.Describe("TaskStatusFromCloser", func() {
	var vault string

	ginkgo.BeforeEach(func() {
		var err error
		vault, err = os.MkdirTemp("", "fleetboard-vault")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "25 Tasks", "Some Task.md"),
			[]byte("---\nstatus: completed\n---\nbody"), 0o644,
		)).To(gomega.Succeed())
	})

	ginkgo.AfterEach(func() {
		_ = os.RemoveAll(vault)
	})

	text := func(s string) func(fleetboard.FeedRecord) string {
		return func(fleetboard.FeedRecord) string { return s }
	}

	ginkgo.It("reads the anchored task's status from the closer's own link", func() {
		closer := "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"
		got := fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(closer), []string{vault})
		gomega.Expect(got).To(gomega.Equal("completed"))
	})

	ginkgo.It("returns empty when there is no link or the file is absent", func() {
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text("no link here"), []string{vault})).To(gomega.BeEmpty())

		missing := "📌 Task: [X](obsidian://open?vault=V&file=25%20Tasks%2FMissing)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(missing), []string{vault})).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a link that escapes the vault", func() {
		// A file that WOULD resolve through `..` if the guard were absent — otherwise
		// the assertion passes on a missing file and proves nothing (chunk 9).
		root, err := os.MkdirTemp("", "fleetboard-root")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer func() { _ = os.RemoveAll(root) }()
		vaultDir := filepath.Join(root, "vault")
		gomega.Expect(os.MkdirAll(vaultDir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(root, "outside.md"), []byte("---\nstatus: completed\n---\n"), 0o644,
		)).To(gomega.Succeed())

		escape := "📌 Task: [X](obsidian://open?vault=V&file=../outside)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(escape), []string{vaultDir})).To(gomega.BeEmpty())
	})

	ginkgo.It("decodes a path like the Python: + stays a plus", func() {
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "25 Tasks", "A+B Task.md"),
			[]byte("---\nstatus: in_progress\n---\nbody"), 0o644,
		)).To(gomega.Succeed())
		plus := "📌 Task: [X](obsidian://open?vault=V&file=25%20Tasks%2FA+B%20Task)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(plus), []string{vault})).To(gomega.Equal("in_progress"))
	})
})
