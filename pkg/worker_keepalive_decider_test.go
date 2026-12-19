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
		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = fixtureWorkerPageProbe(taskPage)
		return decider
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
			"goal/My Goal":   false,
			"topic/My Topic": true,
		}).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"))
	})

	ginkgo.It("resumes when neither the goal manager nor its topic is live", func() {
		vault := writeTask()
		decision, err := decider(vault, map[string]bool{
			"goal/My Goal":   false,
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
		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = fixtureWorkerPageProbe(taskPage)
		decision, err := decider.Decide(ctx)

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
		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = fixtureWorkerPageProbe(taskPage)
		decision, err := decider.Decide(ctx)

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
		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = fixtureWorkerPageProbe(taskPage)
		decision, err := decider.Decide(ctx)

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
		decider := NewWorkerKeepaliveDecider(
			vault, "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = fixtureWorkerPageProbe(goalLessPage)
		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})
})

var _ = ginkgo.Describe("worker keep-alive vault-api page probe", func() {
	ctx := context.Background()

	page := "---\nstatus: in_progress\nphase: execution\nclaude_session_id: s1\n---\n\n# Tasks\n\n- [ ] one open box\n"

	owner := OwnerContext{
		TopicOf: map[string]string{},
		SubjectLive: func(_, _ string) *bool {
			value := false
			return &value
		},
	}

	ginkgo.It("answers from the vault-api row and body, not a disk page", func() {
		decider := NewWorkerKeepaliveDecider(
			ginkgo.GinkgoT().TempDir(), "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
			row, body := fixtureKeepaliveRow(page)
			row.SessionID = "row-session"
			return WorkerKeepalivePage{Row: row, Body: body}, true, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
		gomega.Expect(decision.SessionID).To(gomega.Equal("row-session"),
			"the vault-api row's session id wins over the fixture page")
	})

	ginkgo.It("fails closed when the vault-api page probe reports an outage", func() {
		decider := NewWorkerKeepaliveDecider(
			ginkgo.GinkgoT().TempDir(), "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
			return WorkerKeepalivePage{}, false, ErrVaultAPIUnavailable
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"),
			"an outage must never read as an absent session (a resume)")
	})

	ginkgo.It("answers cannot-tell when the vault-api holds no such task row", func() {
		decider := NewWorkerKeepaliveDecider(
			ginkgo.GinkgoT().TempDir(), "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
			return WorkerKeepalivePage{}, false, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})

	ginkgo.It("reads the defer date from the raw scalar, not the parsed field", func() {
		row, body := fixtureKeepaliveRow(
			"---\nstatus: in_progress\ndefer_date: \"2099-01-01\"\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		)
		// vault-api renders a date-only defer as an instant in `defer_date`; the
		// decider's date-only grammar lives on the raw scalar.
		row.DeferDate = ""
		decider := NewWorkerKeepaliveDecider(
			ginkgo.GinkgoT().TempDir(), "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
			return WorkerKeepalivePage{Row: row, Body: body}, true, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"),
			"a deferred task is a snooze, not a death")
	})

	ginkgo.It("fails closed when vault-api reports an unparseable defer_date", func() {
		row, body := fixtureKeepaliveRow(
			"---\nstatus: in_progress\ndefer_date: \"not-a-date\"\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		)
		gomega.Expect(row.DeferDateInvalid).To(gomega.BeTrue())
		gomega.Expect(row.DeferDate).To(gomega.BeEmpty())
		decider := NewWorkerKeepaliveDecider(
			ginkgo.GinkgoT().TempDir(), "My Task",
			func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil },
			owner,
		)
		decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
			return WorkerKeepalivePage{Row: row, Body: body}, true, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"),
			"an unreadable defer must never read as absent and license a resume")
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("could not be read"))
	})

	ginkgo.It("matches the task row only in the tasks folder, never a same-named page elsewhere", func() {
		reader := &workerPageReaderFake{pages: map[string]string{"t-other": "OTHER", "t-right": "RIGHT"}}
		rows := []VaultAPIRow{
			{ID: "t-other", Title: "My Task", Path: "50 Notes/My Task.md"},
			{ID: "t-right", Title: "My Task", Path: "25 Tasks/My Task.md"},
		}
		probe := NewWorkerKeepaliveVaultAPIPageProbeFromRows(reader, "/vault", "vault", "25 Tasks", "My Task", rows, nil)

		page, found, err := probe(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(page.Row.ID).To(gomega.Equal("t-right"))
		gomega.Expect(page.Body).To(gomega.Equal("RIGHT"))
		gomega.Expect(reader.ids).To(gomega.Equal([]string{"t-right"}))
	})

	ginkgo.It("matches the row when the tasks folder is the absolute path resolve-folders returns", func() {
		reader := &workerPageReaderFake{pages: map[string]string{"t-right": "RIGHT"}}
		rows := []VaultAPIRow{
			{ID: "t-right", Title: "My Task", Path: "25 Tasks/My Task.md"},
		}
		probe := NewWorkerKeepaliveVaultAPIPageProbeFromRows(
			reader, "/Users/x/vault", "vault", "/Users/x/vault/25 Tasks", "My Task", rows, nil,
		)

		page, found, err := probe(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(found).To(gomega.BeTrue(),
			"the absolute tasks folder is made vault-relative before matching a row path")
		gomega.Expect(page.Row.ID).To(gomega.Equal("t-right"))
	})

	ginkgo.It("answers not found when only a same-named page outside the tasks folder exists", func() {
		reader := &workerPageReaderFake{}
		rows := []VaultAPIRow{
			{ID: "t-other", Title: "My Task", Path: "50 Notes/My Task.md"},
		}
		probe := NewWorkerKeepaliveVaultAPIPageProbeFromRows(reader, "/vault", "vault", "25 Tasks", "My Task", rows, nil)

		_, found, err := probe(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(reader.ids).To(gomega.BeEmpty())
	})

	ginkgo.It("surfaces a row-list error rather than reading it as an empty vault", func() {
		reader := &workerPageReaderFake{}
		probe := NewWorkerKeepaliveVaultAPIPageProbeFromRows(
			reader, "/vault", "vault", "25 Tasks", "My Task", nil, ErrVaultAPIUnavailable,
		)

		_, found, err := probe(ctx)

		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("resolves an absolute tasks folder to its vault-relative path", func() {
		gomega.Expect(workerDirRelative("/vault", "/vault/25 Tasks")).To(gomega.Equal("25 Tasks"))
		gomega.Expect(workerDirRelative("/vault", "")).To(gomega.Equal("25 Tasks"))
		gomega.Expect(workerDirRelative("/vault", "Tasks")).To(gomega.Equal("Tasks"))
	})
})

// workerPageReaderFake answers the record-endpoint read from a fixed map.
type workerPageReaderFake struct {
	pages map[string]string
	ids   []string
}

func (f *workerPageReaderFake) Page(_ context.Context, _, id, _ string) (VaultAPIPage, error) {
	f.ids = append(f.ids, id)
	return VaultAPIPage{Body: f.pages[id]}, nil
}
