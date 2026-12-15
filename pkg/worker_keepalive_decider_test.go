// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("worker keep-alive owner ladder", func() {
	ctx := context.Background()

	// A task whose goal manager is gone. The retired script walked goal manager →
	// declaring topic → fleet; a decider that stops at the goal manager resumes a
	// worker a live topic manager owns.
	taskPage := "---\nstatus: in_progress\nphase: execution\ngoals:\n    - '[[My Goal]]'\nclaude_session_id: s1\n---\n\n# Tasks\n\n- [ ] one open box\n"

	decider := func(vault string, live map[string]bool) *WorkerKeepaliveDecider {
		owner := OwnerContext{
			TopicOf: map[string]string{"My Goal": "My Topic"},
			SubjectLive: func(kind, name string) *bool {
				value := live[kind+"/"+name]
				return &value
			},
		}
		return NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
	}

	writeTask := func() string {
		vault := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "My Task.md"), []byte(taskPage), 0o600)).To(gomega.Succeed())
		return vault
	}

	ginkgo.It("keeps the row for the topic that declares the task's goal", func() {
		vault := writeTask()
		decision, err := decider(vault, map[string]bool{
			"goal/My Goal":  false,
			"topic/My Topic": true,
		}).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"))
	})

	ginkgo.It("resumes when neither the goal manager nor its topic is live", func() {
		vault := writeTask()
		decision, err := decider(vault, map[string]bool{
			"goal/My Goal":  false,
			"topic/My Topic": false,
		}).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
	})

	ginkgo.It("answers cannot-tell when the topic probe cannot answer", func() {
		vault := writeTask()
		owner := OwnerContext{
			TopicOf: map[string]string{"My Goal": "My Topic"},
			SubjectLive: func(kind, name string) *bool {
				if kind == "topic" {
					return nil
				}
				value := false
				return &value
			},
		}
		decision, err := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})

	ginkgo.It("hands up past a goal manager whose loop is unarmed and resumes from the fleet", func() {
		vault := writeTask()
		owner := OwnerContext{
			TopicOf: map[string]string{},
			SubjectOwnership: func(kind, name string) Ownership {
				return Ownership{Verdict: OwnershipCannotTell, Reason: "loop-unarmed"}
			},
		}
		decision, err := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
	})

	ginkgo.It("answers cannot-tell when a goal manager is date-gated (SLEEPING)", func() {
		vault := writeTask()
		owner := OwnerContext{
			TopicOf: map[string]string{},
			SubjectOwnership: func(kind, name string) Ownership {
				return Ownership{Verdict: OwnershipCannotTell, Reason: "loop-sleeping"}
			},
		}
		decision, err := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})
})

var _ = ginkgo.Describe("worker keep-alive unreadable topic map", func() {
	ctx := context.Background()

	// A goal-less task whose only possible owner is its own topic. When the
	// task→topic map could not be read, `TopicOf` is nil and `ResolveOwner`
	// cannot see that topic — so without the `TopicUnreadable` guard the row
	// falls to the fleet and is resumed while that topic manager is live. The
	// Python's `keeper_detail` refused the same way (`cannot-tell`).
	goalLessPage := "---\nstatus: in_progress\nphase: execution\nclaude_session_id: s1\n---\n\n# Tasks\n\n- [ ] one open box\n"

	ginkgo.It("answers cannot-tell rather than resuming when the topic map could not be read", func() {
		vault := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "My Task.md"), []byte(goalLessPage), 0o600)).To(gomega.Succeed())

		owner := OwnerContext{
			TopicOf:         nil,
			TopicUnreadable: true,
			SubjectLive: func(_, _ string) *bool {
				value := false
				return &value
			},
		}
		decision, err := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})
})

var _ = ginkgo.Describe("worker keep-alive absolute tasks folder", func() {
	ctx := context.Background()

	// The keep-alive tick resolves a vault's folder through `resolve-folders.py`,
	// which prints `filepath.Join(vaultRoot, folder)`, and hands that ABSOLUTE path
	// straight through as Dir. Joining it onto VaultPath again nests it
	// (`/vault/vault/25 Tasks`), os.ReadDir fails, and every production decision
	// reads `cannot-tell` for a page that exists.
	ginkgo.It("reads the page from an absolute Dir instead of nesting it under VaultPath", func() {
		vault := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "My Task.md"),
			[]byte("---\nstatus: in_progress\nphase: execution\nclaude_session_id: s1\n---\n\n# Tasks\n\n- [ ] one open box\n"),
			0o600,
		)).To(gomega.Succeed())

		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			OwnerContext{
				TopicOf: map[string]string{},
				SubjectLive: func(_, _ string) *bool {
					value := false
					return &value
				},
			},
		)
		decider.Dir = dir

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
	})
})
