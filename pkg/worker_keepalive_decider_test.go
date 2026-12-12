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

	ginkgo.It("keeps the row when the topic probe cannot answer", func() {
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
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"))
	})
})
