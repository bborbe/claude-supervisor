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

func resolveFixture(ctx context.Context, vault string) []Task {
	_, members, err := ResolveSubject(ctx, diskSubjectSource{}, vault, "Parity Topic")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	tasks, err := ResolveTracked(ctx, diskTaskSource{}, vault, members)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return tasks
}

var _ = ginkgo.Describe("diverges from the pinned python reference by design", func() {
	ctx := context.Background()

	ginkgo.It("does not match the python digest stored for the fixture vault", func() {
		file := filepath.Join("..", "..", "testdata", "sweepgate", "state", "parity-topic.json")
		pythonDigest, failReason, err := LoadStored(ctx, file)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(failReason).To(gomega.BeEmpty())

		tasks := resolveFixture(ctx, fixtureVault())
		goDigest := Digest(tasks)

		ginkgo.GinkgoWriter.Printf("file=%s python_digest=%s go_digest=%s\n",
			file, pythonDigest, goDigest)
		// ⚠️ The divergence is the change, not a regression: the port is
		// classification-keyed while the pinned reference still hashes
		// `progress_hash` and the raw liveness word. See digest.go's docstring and
		// docs/sweep-gate.md § Divergences. This assertion is what fails if the two
		// ever silently re-converge — a reader who re-adds `progress_hash` to
		// silence a "digest changed" report has reverted the fix.
		gomega.Expect(goDigest).NotTo(gomega.Equal(pythonDigest))
	})
})

var _ = ginkgo.Describe("computes the digest from the classification, not the page text", func() {
	base := func() []Task {
		return []Task{
			{
				Name: "Alpha", Status: "in_progress", Phase: "execution",
				Session: "session-alpha", ProgressHash: "progress-alpha",
			},
			{
				Name: "Beta", Status: "next", Phase: "", Session: "",
				ProgressHash: "progress-beta",
			},
		}
	}

	ginkgo.It("moves on a status change", func() {
		changed := base()
		changed[0].Status = "completed"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves on a phase change", func() {
		changed := base()
		changed[0].Phase = "human_review"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves on a session id change", func() {
		changed := base()
		changed[0].Session = "session-other"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves when a task is added", func() {
		changed := append(base(), Task{Name: "Gamma"})
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves when a task is removed", func() {
		changed := base()[:1]
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	// ⚠️ Inverted from the pre-change contract, and this is the fix's whole point.
	ginkgo.It("does NOT move on a new Progress entry", func() {
		changed := base()
		changed[0].ProgressHash = "progress-alpha-updated"
		gomega.Expect(Digest(changed)).To(gomega.Equal(Digest(base())))
	})

	// ⚠️ Measurement probe (task a867ceb9-76c3-403b-aada-44108dddc246): the
	// `liveness_dead` term is removed, so NO liveness value moves the digest.
	// This test is the positive proof the input left the digest.
	ginkgo.It("does NOT move on any liveness value", func() {
		for _, liveness := range []string{"", "live", "parked", "none"} {
			changed := base()
			changed[0].Liveness = liveness
			gomega.Expect(Digest(changed)).To(gomega.Equal(Digest(base())))
		}
	})

	ginkgo.It("does NOT move when a live owner goes absent", func() {
		live := base()
		live[0].Liveness = "live"
		dead := base()
		dead[0].Liveness = "none"
		gomega.Expect(Digest(dead)).To(gomega.Equal(Digest(live)))
	})

	ginkgo.It("moves when a row goes stuck", func() {
		changed := base()
		changed[0].Stuck = true
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves on a checkbox tick", func() {
		changed := base()
		changed[0].Met = "3/15"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves on a defer date appearing", func() {
		changed := base()
		changed[0].DeferDate = "2026-12-21"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves when a defer date comes due", func() {
		// The defer_date VALUE is the same string before and after the date
		// passes, so only the Deferred bit (IsDeferred at the tick's instant)
		// can carry a defer coming due into the digest.
		before := base()
		before[0].DeferDate = "2026-12-21"
		before[0].Deferred = true
		after := base()
		after[0].DeferDate = "2026-12-21"
		after[0].Deferred = false
		gomega.Expect(Digest(after)).NotTo(gomega.Equal(Digest(before)))
	})

	ginkgo.It("does NOT move while a defer date stays deferred", func() {
		first := base()
		first[0].DeferDate = "2026-12-21"
		first[0].Deferred = true
		second := base()
		second[0].DeferDate = "2026-12-21"
		second[0].Deferred = true
		gomega.Expect(Digest(second)).To(gomega.Equal(Digest(first)))
	})

	ginkgo.It("moves on a declared blocker", func() {
		changed := base()
		changed[0].BlockedBy = []string{"Other Task"}
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("does NOT move when the same blockers are reordered", func() {
		a := base()
		a[0].BlockedBy = []string{"One", "Two"}
		b := base()
		b[0].BlockedBy = []string{"Two", "One"}
		gomega.Expect(Digest(a)).To(gomega.Equal(Digest(b)))
	})

	ginkgo.It("moves when an operator flag lands", func() {
		changed := base()
		changed[0].OperatorFlagged = true
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("moves on a declared wait", func() {
		changed := base()
		changed[0].DeclaredWait = "CI run"
		gomega.Expect(Digest(changed)).NotTo(gomega.Equal(Digest(base())))
	})

	ginkgo.It("does not move when a task outside the tracked set changes", func() {
		vault := fixtureVault()
		before := Digest(resolveFixture(context.Background(), vault))

		copied := ginkgo.GinkgoT().TempDir()
		copyTree(copied, vault)
		untracked := filepath.Join(copied, "25 Tasks", "Untracked Goal Task.md")
		gomega.Expect(os.WriteFile(untracked,
			[]byte("---\nstatus: completed\nphase: execution\ngoals: ['[[Untracked Goal]]']\n---\n"),
			0o600)).To(gomega.Succeed())

		after := Digest(resolveFixture(context.Background(), copied))
		gomega.Expect(after).To(gomega.Equal(before))
	})

	ginkgo.It("is independent of the input order", func() {
		reversed := []Task{base()[1], base()[0]}
		gomega.Expect(Digest(reversed)).To(gomega.Equal(Digest(base())))
	})

	ginkgo.It("defaults stuck to false", func() {
		enriched := base()
		for i := range enriched {
			enriched[i].Stuck = false
		}
		gomega.Expect(Digest(enriched)).To(gomega.Equal(Digest(base())))
	})
})

// copyTree recursively copies src into dst.
func copyTree(dst, src string) {
	entries, err := os.ReadDir(src)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			gomega.Expect(os.MkdirAll(dstPath, 0o750)).To(gomega.Succeed())
			copyTree(dstPath, srcPath)
			continue
		}
		raw, err := os.ReadFile(srcPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(dstPath, raw, 0o600)).To(gomega.Succeed())
	}
}
