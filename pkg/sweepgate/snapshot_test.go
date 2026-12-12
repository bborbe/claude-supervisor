// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixtureVault is the checked-in parity vault, relative to this package's test
// working directory.
func fixtureVault() string {
	return filepath.Join("..", "..", "testdata", "sweepgate", "vault")
}

var _ = ginkgo.Describe("resolves the tracked set from a fixture vault", func() {
	ctx := context.Background()

	ginkgo.It("resolves the topic subject to its declared members", func() {
		branch, members, err := ResolveSubject(ctx, diskSubjectSource{}, fixtureVault(), "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(branch).To(gomega.Equal("topic"))
		gomega.Expect(members).To(gomega.Equal([]string{"Parity Goal"}))
	})

	ginkgo.It("resolves the goal subject by folder alone", func() {
		branch, members, err := ResolveSubject(ctx, diskSubjectSource{}, fixtureVault(), "Parity Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(branch).To(gomega.Equal("goal"))
		gomega.Expect(members).To(gomega.Equal([]string{"Parity Goal"}))
	})

	ginkgo.It("returns exactly the expected tracked names, sorted", func() {
		_, members, err := ResolveSubject(ctx, diskSubjectSource{}, fixtureVault(), "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		tasks, err := ResolveTracked(ctx, diskTaskSource{}, fixtureVault(), members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		names := make([]string, 0, len(tasks))
		for _, task := range tasks {
			names = append(names, task.Name)
		}
		gomega.Expect(names).To(gomega.Equal([]string{
			"Aborted Task",
			"Backlog Task",
			"Blocked Task",
			"Completed Task",
			"Declared Wait Task",
			"Deferred Task",
			"Hold Task",
			"Human Execution Task",
			"Human Review Task",
			"Multi Goal Task",
			"Next Task",
			"Planning Task",
		}))
	})

	ginkgo.It("lists a multi-goal task once", func() {
		_, members, err := ResolveSubject(ctx, diskSubjectSource{}, fixtureVault(), "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		tasks, err := ResolveTracked(ctx, diskTaskSource{}, fixtureVault(), members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		count := 0
		for _, task := range tasks {
			if task.Name == "Multi Goal Task" {
				count++
			}
		}
		gomega.Expect(count).To(gomega.Equal(1))
	})

	ginkgo.It("keeps the untracked-goal control out of the set", func() {
		_, members, err := ResolveSubject(ctx, diskSubjectSource{}, fixtureVault(), "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		tasks, err := ResolveTracked(ctx, diskTaskSource{}, fixtureVault(), members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, task := range tasks {
			gomega.Expect(task.Name).NotTo(gomega.Equal("Untracked Goal Task"))
		}
	})

	ginkgo.It("fails closed when the task source cannot list the vault", func() {
		// A missing `25 Tasks/` used to answer an empty set with a nil error, which
		// reads to every caller as "this vault tracks no tasks" — the fail-open
		// direction the tick must not take, because the same shape hides an
		// unreachable index behind a quiet frame. The seam now reports the failure
		// and ResolveTracked propagates it.
		vault := ginkgo.GinkgoT().TempDir()
		tasks, err := ResolveTracked(ctx, diskTaskSource{}, vault, []string{"Parity Goal"})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(tasks).To(gomega.BeNil())
	})

	ginkgo.It("refuses an ambiguous subject naming both paths", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "23 Topics"), 0o750)).To(gomega.Succeed())
		goal := filepath.Join(vault, "24 Goals", "Both.md")
		topic := filepath.Join(vault, "23 Topics", "Both.md")
		gomega.Expect(os.WriteFile(goal, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(topic, []byte("---\npage_type: topic\n---\n"), 0o600)).
			To(gomega.Succeed())
		_, _, err := ResolveSubject(ctx, diskSubjectSource{}, vault, "Both")
		gomega.Expect(err).To(gomega.HaveOccurred())
		// The refusal names both pages by their vault-relative paths. Absolute
		// paths were what it printed while it stat-ed them; it reads the index's
		// listings now, so the relative page path is the handle that identifies
		// what resolved.
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("24 Goals/Both.md"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("23 Topics/Both.md"))
	})

	ginkgo.It("refuses a subject that resolves no page", func() {
		_, _, err := ResolveSubject(ctx, diskSubjectSource{}, ginkgo.GinkgoT().TempDir(), "Missing")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	// ⚠️ The `page_type: topic` conjunct is GONE, and this is the test that records
	// why. It used to decide whether a page under `23 Topics/` was a topic at all,
	// which meant reading the page before it could be resolved. The index's own
	// topics listing answers that question now — a page reaches that listing only
	// because the index classified it as a topic — so the conjunct became a second
	// definition of a rule the index already owns, and one that cost a page read
	// per subject to apply.
	//
	// The behaviour it guarded is preserved one layer down: vault-api's topics
	// endpoint is the classifier, so a page it does not list is not a topic here
	// either. What changed is that this package no longer re-checks it.
	ginkgo.It("resolves a page the topics listing holds, whatever its page_type", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "23 Topics"), 0o750)).To(gomega.Succeed())
		topic := filepath.Join(vault, "23 Topics", "Untyped.md")
		gomega.Expect(os.WriteFile(topic, []byte("---\nstatus: in_progress\n---\n\n## Goals\n"), 0o600)).
			To(gomega.Succeed())
		branch, _, err := ResolveSubject(ctx, diskSubjectSource{}, vault, "Untyped")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(branch).To(gomega.Equal("topic"),
			"the listing is the authority; the page_type conjunct is not re-applied here")
	})

	// The positive half of the same guard: the identical page WITH the conjunct
	// resolves as a topic. Without it the refusal above would also pass on a
	// resolver that refused every topic page.
	ginkgo.It("resolves a topic page that carries page_type: topic", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "23 Topics"), 0o750)).To(gomega.Succeed())
		topic := filepath.Join(vault, "23 Topics", "Typed.md")
		gomega.Expect(os.WriteFile(topic, []byte("---\npage_type: topic\n---\n\n## Goals\n"), 0o600)).
			To(gomega.Succeed())
		branch, _, err := ResolveSubject(ctx, diskSubjectSource{}, vault, "Typed")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(branch).To(gomega.Equal("topic"))
	})

	ginkgo.It("reads the task mtime from the descriptor", func() {
		task, ok, err := ReadTask(ctx, filepath.Join(fixtureVault(), "25 Tasks", "Next Task.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Name).To(gomega.Equal("Next Task"))
		gomega.Expect(task.Mtime.IsZero()).To(gomega.BeFalse())
	})

	ginkgo.It("returns false with no error for an unreadable task", func() {
		_, ok, err := ReadTask(ctx, filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("composes the snapshotter", func() {
		snapshotter := NewVaultSnapshotter(withDiskSources(Config{Vault: fixtureVault()}))
		snapshot, err := snapshotter.Snapshot(ctx, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(snapshot.Branch).To(gomega.Equal("topic"))
		gomega.Expect(snapshot.Members).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(snapshot.Tasks).To(gomega.HaveLen(12))
	})
})
