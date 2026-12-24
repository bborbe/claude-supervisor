// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrecommend_test

import (
	"bytes"
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerrecommend"
)

const goalBody = "# Success Criteria\n\n- [ ] SC1: ship it\n\n# Definition of Done\n\n- [x] DoD1: done\n"

var _ = ginkgo.Describe("ManagerRecommend review fixes", func() {
	ginkgo.Describe("an unknown or incomplete subject", func() {
		ginkgo.It("errors when the subject page is missing", func() {
			pages := fakePages{pages: map[string]managerrecommend.Page{}}
			_, err := managerrecommend.Decider{Pages: pages}.
				Decide(context.Background(), managerrecommend.TierGoal, "Missing", today)
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
		ginkgo.It("errors when a closing section is absent", func() {
			pages := fakePages{pages: map[string]managerrecommend.Page{
				"goal/Subject": {Title: "Subject", Body: "# Success Criteria\n\n- [x] SC1: done\n"},
			}}
			_, err := managerrecommend.Decider{Pages: pages}.
				Decide(context.Background(), managerrecommend.TierGoal, "Subject", today)
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})

	ginkgo.Describe("task classification fixes", func() {
		subject := managerrecommend.Page{Title: "Subject", Body: goalBody}
		task := func(title, status, phase string) managerrecommend.Page {
			return managerrecommend.Page{
				Title: title, Status: status, Phase: phase,
				Goals: []string{"Subject"}, Body: "# Tasks\n\n- [ ] work — SC1\n",
			}
		}
		ginkgo.It("treats a hold task as waiting on the operator", func() {
			work := task("Work", "hold", "execution")
			pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})
		ginkgo.It("treats a backlog task as waiting, not movable", func() {
			work := task("Work", "backlog", "execution")
			pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
		})
		ginkgo.It("treats a human_review task as waiting on the operator", func() {
			work := task("Work", "in_progress", "human_review")
			pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
			gomega.Expect(decision.Recommend).To(gomega.BeEmpty())
		})
		ginkgo.It("does not treat an unresolvable blocker as cleared", func() {
			work := task("Work", "in_progress", "execution")
			work.BlockedBy = []string{"[[Missing Blocker]]"}
			pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitBlocked))
			gomega.Expect(decision.Recommend).To(gomega.BeEmpty())
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})
		ginkgo.It("does not treat an aborted blocker as cleared", func() {
			work := task("Work", "in_progress", "execution")
			work.BlockedBy = []string{"[[Aborted]]"}
			blocker := task("Aborted", "aborted", "execution")
			blocker.Body = "# Tasks\n\n- [ ] unrelated\n"
			pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work, blocker}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitBlocked))
		})
	})

	ginkgo.Describe("checkbox parsing fixes", func() {
		ginkgo.It("reads an indented checkbox and a CRLF body", func() {
			body := "# Success Criteria\r\n\r\n  - [ ] SC1: ship it\r\n\r\n# Definition of Done\r\n\r\n- [x] DoD1: done\r\n"
			pages := fakePages{pages: map[string]managerrecommend.Page{
				"goal/Subject": {Title: "Subject", Body: body},
			}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.OpenItems).To(gomega.HaveLen(1))
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
		})
		ginkgo.It("ignores a checkbox inside a fenced code block", func() {
			body := "# Success Criteria\n\n- [x] SC1: done\n\n```\n- [ ] not a box\n```\n\n# Definition of Done\n\n- [x] DoD1: done\n"
			pages := fakePages{pages: map[string]managerrecommend.Page{
				"goal/Subject": {Title: "Subject", Body: body},
			}}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.OpenItems).To(gomega.BeEmpty())
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateClose))
		})
	})

	ginkgo.Describe("Run and VaultPages", func() {
		ginkgo.It("exits 2 on missing usage, flags and a bad date", func() {
			var out, errOut bytes.Buffer
			gomega.Expect(managerrecommend.Run(context.Background(), nil, nil, &out, &errOut)).To(gomega.Equal(2))
			gomega.Expect(managerrecommend.Run(context.Background(), []string{"decide"}, nil, &out, &errOut)).To(gomega.Equal(2))
			gomega.Expect(managerrecommend.Run(context.Background(), []string{
				"decide", "--vault", "v", "--tier", "goal", "--subject", "S", "--today", "nope",
			}, nil, &out, &errOut)).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.BeEmpty())
		})
		ginkgo.It("exits 2 when the subject is missing", func() {
			var out, errOut bytes.Buffer
			code := managerrecommend.Run(context.Background(), []string{
				"decide", "--vault", "v", "--tier", "goal", "--subject", "Missing", "--today", today,
			}, emptyReader{}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.BeEmpty())
		})
		ginkgo.It("reads PhaseRaw over Phase and decodes the defer date", func() {
			reader := rowReader{rows: []pkg.VaultAPIRow{{
				ID: "1", Title: "Work", Status: "in_progress", Phase: "execution",
				PhaseRaw: "human_review", PhaseSet: true,
				Goals: []string{"[[Subject]]"}, DeferDateRaw: "2027-01-05",
			}}}
			pages := &managerrecommend.VaultPages{Reader: reader, Vault: "v"}
			tasks, err := pages.Tasks(context.Background())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(tasks).To(gomega.HaveLen(1))
			gomega.Expect(tasks[0].Phase).To(gomega.Equal("human_review"))
			gomega.Expect(tasks[0].DeferDate).To(gomega.Equal("2027-01-05"))
			gomega.Expect(tasks[0].Goals).To(gomega.Equal([]string{"Subject"}))
		})
	})
})

var _ = ginkgo.Describe("ManagerRecommend round-3 review fixes", func() {
	subject := managerrecommend.Page{Title: "Subject", Body: goalBody}
	work := func(status, phase string) managerrecommend.Page {
		return managerrecommend.Page{
			Title: "Work", Status: status, Phase: phase,
			Goals: []string{"Subject"}, Body: "# Tasks\n\n- [ ] work — SC1\n",
		}
	}
	ginkgo.It("treats status next as ready to start, not waiting on the operator", func() {
		row := work("next", "execution")
		pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{row}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
	})
	ginkgo.It("never lets a future defer_date hide an unapproved todo task", func() {
		row := work("in_progress", "todo")
		row.DeferDate = "2027-01-05"
		pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{row}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
		gomega.Expect(decision.Defer).To(gomega.BeNil())
	})
	ginkgo.It("never lets a future defer_date hide a human_review task", func() {
		row := work("in_progress", "human_review")
		row.DeferDate = "2027-01-05"
		pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{row}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
		gomega.Expect(decision.Defer).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("ManagerRecommend round-2 review fixes", func() {
	ginkgo.It("rejects a defer date with trailing junk and accepts RFC3339", func() {
		_, ok := managerrecommend.ParseDay("2026-12-24xyz")
		gomega.Expect(ok).To(gomega.BeFalse())
		_, ok = managerrecommend.ParseDay("2026-12-24T10:00:00+01:00")
		gomega.Expect(ok).To(gomega.BeTrue())
	})
	ginkgo.It("blocks on a plain scalar blocker name with no wikilink", func() {
		subject := managerrecommend.Page{Title: "Subject", Body: goalBody}
		work := managerrecommend.Page{
			Title: "Work", Status: "in_progress", Phase: "execution",
			Goals: []string{"Subject"}, Body: "# Tasks\n\n- [ ] work — SC1\n",
			BlockedByScalar: true, BlockedByRaw: "Missing Blocker",
		}
		pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitBlocked))
		gomega.Expect(decision.Defer).To(gomega.BeNil())
	})
	ginkgo.It("does not append a closed item's continuation to an open item", func() {
		body := "# Success Criteria\n\n- [ ] SC1: first\n  open continuation\n- [x] SC2: closed\n  closed continuation\n\n# Definition of Done\n\n- [x] DoD1: done\n"
		pages := fakePages{pages: map[string]managerrecommend.Page{
			"goal/Subject": {Title: "Subject", Body: body},
		}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.OpenItems).To(gomega.HaveLen(1))
		gomega.Expect(decision.OpenItems[0]).NotTo(gomega.ContainSubstring("closed continuation"))
	})
	ginkgo.It("does not credit a task whose label appears outside its Tasks section", func() {
		subject := managerrecommend.Page{Title: "Subject", Body: goalBody}
		work := managerrecommend.Page{
			Title: "Work", Status: "in_progress", Phase: "execution",
			Goals: []string{"Subject"},
			Body:  "# Tasks\n\n- [ ] unrelated\n\n# Progress\n\nMentioned SC1 once.\n",
		}
		pages := fakePages{pages: map[string]managerrecommend.Page{"goal/Subject": subject}, tasks: []managerrecommend.Page{work}}
		decision := decide(managerrecommend.TierGoal, "Subject", pages)
		gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
		gomega.Expect(decision.Recommend[0].Action).To(gomega.Equal("file-task"))
	})
	ginkgo.It("errors when a member task page cannot be read", func() {
		subject := managerrecommend.Page{Title: "Subject", Body: goalBody}
		work := managerrecommend.Page{
			Title: "Work", Status: "in_progress", Phase: "execution",
			Goals: []string{"Subject"},
		}
		pages := failingPages{fakePages: fakePages{
			pages: map[string]managerrecommend.Page{"goal/Subject": subject},
			tasks: []managerrecommend.Page{work},
		}}
		_, err := managerrecommend.Decider{Pages: pages}.
			Decide(context.Background(), managerrecommend.TierGoal, "Subject", today)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
	ginkgo.It("errors on two pages with one title", func() {
		reader := rowReader{rows: []pkg.VaultAPIRow{
			{ID: "1", Title: "Dup"}, {ID: "2", Title: "Dup"},
		}}
		pages := &managerrecommend.VaultPages{Reader: reader, Vault: "v"}
		_, _, err := pages.Page(context.Background(), "task", "Dup")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

// failingPages fails every task page read.
type failingPages struct{ fakePages }

func (f failingPages) Page(
	ctx context.Context, kind, title string,
) (managerrecommend.Page, bool, error) {
	if kind == "task" {
		return managerrecommend.Page{}, false, context.DeadlineExceeded
	}
	return f.fakePages.Page(ctx, kind, title)
}

type emptyReader struct{}

func (emptyReader) ListVaultFields(
	_ context.Context, _, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (emptyReader) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

type rowReader struct{ rows []pkg.VaultAPIRow }

func (r rowReader) ListVaultFields(
	_ context.Context, kind, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if kind == "task" {
		return r.rows, nil
	}
	return nil, nil
}

func (r rowReader) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}
