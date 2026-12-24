// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrecommend_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerrecommend"
)

const today = "2026-12-24"

// fakePages answers from maps: pages by kind/title and the task list.
type fakePages struct {
	pages map[string]managerrecommend.Page
	tasks []managerrecommend.Page
}

func (f fakePages) Page(
	_ context.Context, kind, title string,
) (managerrecommend.Page, bool, error) {
	page, ok := f.pages[kind+"/"+title]
	if ok && kind == "task" {
		for _, task := range f.tasks {
			if task.Title == title {
				return task, true, nil
			}
		}
	}
	return page, ok, nil
}

func (f fakePages) Tasks(_ context.Context) ([]managerrecommend.Page, error) {
	return f.tasks, nil
}

func decide(tier managerrecommend.Tier, subject string, pages fakePages) managerrecommend.Decision {
	decision, err := managerrecommend.Decider{Pages: pages}.
		Decide(context.Background(), tier, subject, today)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return decision
}

var _ = ginkgo.Describe("ManagerRecommend", func() {
	ginkgo.Describe("a subject with every item met", func() {
		it := func(tier managerrecommend.Tier, body string) {
			pages := fakePages{pages: map[string]managerrecommend.Page{
				string(tier) + "/Subject": {Title: "Subject", Body: body},
			}}
			decision := decide(tier, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateClose))
			gomega.Expect(decision.Recommend).To(gomega.BeEmpty())
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		}
		ginkgo.It("closes a goal whose SC and DoD are met", func() {
			it(managerrecommend.TierGoal, "# Success Criteria\n\n- [x] SC1: done\n\n# Definition of Done\n\n- [x] DoD1: done\n")
		})
		ginkgo.It("closes a topic whose SC and Completion Gate are met", func() {
			it(managerrecommend.TierTopic, "# Success Criteria\n\n- [x] SC1: done\n\n# Completion Gate\n\n- [x] G1: done\n")
		})
	})

	ginkgo.Describe("a goal with an open item", func() {
		subject := managerrecommend.Page{
			Title: "Subject",
			Body: "# Success Criteria\n\n- [ ] SC1: ship it\n\n# Definition of Done\n\n- [x] DoD1: done\n",
		}
		task := func(title, phase string, open bool) managerrecommend.Page {
			body := "# Tasks\n\n- [ ] work — SC1\n"
			if !open {
				body = "# Tasks\n\n- [x] work — SC1\n"
			}
			return managerrecommend.Page{Title: title, Phase: phase, Status: "in_progress", Body: body}
		}

		ginkgo.It("recommends only the task that closes the open item", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Subject"}
			other := task("Other", "execution", true)
			other.Goals = []string{"Subject"}
			other.Body = "# Tasks\n\n- [ ] unrelated\n"
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work, other},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Recommend).To(gomega.HaveLen(1))
			gomega.Expect(decision.Recommend[0].Task).To(gomega.Equal("Work"))
			gomega.Expect(decision.Recommend[0].Item).To(gomega.ContainSubstring("SC1"))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("recommends filing a task when no task covers the item", func() {
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Recommend).To(gomega.HaveLen(1))
			gomega.Expect(decision.Recommend[0].Action).To(gomega.Equal("file-task"))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("never defers an unapproved task", func() {
			work := task("Work", "todo", true)
			work.Goals = []string{"Subject"}
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
			gomega.Expect(decision.Recommend).To(gomega.BeEmpty())
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("never defers a task whose defer_date is invalid", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Subject"}
			work.DeferInvalid = true
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("defers to the task's future defer_date when nothing can start now", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Subject"}
			work.DeferDate = "2027-01-05"
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateDefer))
			gomega.Expect(decision.Recommend).To(gomega.BeEmpty())
			gomega.Expect(decision.Defer).NotTo(gomega.BeNil())
			gomega.Expect(decision.Defer.Date).To(gomega.Equal("2027-01-05"))
		})

		ginkgo.It("never defers when the defer_date is already due", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Subject"}
			work.DeferDate = "2026-12-24"
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("never defers a task blocked by an open task with no date", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Subject"}
			work.BlockedBy = []string{"[[Other]]"}
			blocker := task("Other", "execution", true)
			blocker.Body = "# Tasks\n\n- [ ] unrelated\n"
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work, blocker},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitBlocked))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("never defers when an operator question sits beside a deferred item", func() {
			deferred := task("Deferred", "execution", true)
			deferred.Goals = []string{"Subject"}
			deferred.DeferDate = "2027-01-05"
			unapproved := task("Unapproved", "todo", true)
			unapproved.Goals = []string{"Subject"}
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{deferred, unapproved},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateWaitOperator))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("treats an operator-flagged task as work that can move now", func() {
			work := task("Work", "todo", true)
			work.Goals = []string{"Subject"}
			work.OperatorFlagged = true
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Defer).To(gomega.BeNil())
		})

		ginkgo.It("ignores a task that belongs to another goal", func() {
			work := task("Work", "execution", true)
			work.Goals = []string{"Another Goal"}
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"goal/Subject": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierGoal, "Subject", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Recommend[0].Action).To(gomega.Equal("file-task"))
		})
	})

	ginkgo.Describe("a topic with an open Completion Gate item", func() {
		subject := managerrecommend.Page{
			Title:   "Topic",
			Members: []string{"Goal A"},
			Body:    "# Success Criteria\n\n- [x] SC1: done\n\n# Completion Gate\n\n- [ ] G1: gate open\n",
		}
		ginkgo.It("reads a task under a declared goal as covering the gate item", func() {
			work := managerrecommend.Page{
				Title: "Work", Phase: "execution", Status: "in_progress",
				Goals: []string{"Goal A"},
				Body:  "# Tasks\n\n- [ ] close G1\n",
			}
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"topic/Topic": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierTopic, "Topic", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateRecommend))
			gomega.Expect(decision.Recommend).To(gomega.HaveLen(1))
			gomega.Expect(decision.Recommend[0].Task).To(gomega.Equal("Work"))
		})
		ginkgo.It("defers a topic whose only open item waits on a future date", func() {
			work := managerrecommend.Page{
				Title: "Work", Phase: "execution", Status: "in_progress",
				Goals: []string{"Goal A"}, DeferDate: "2027-02-01",
				Body: "# Tasks\n\n- [ ] close G1\n",
			}
			pages := fakePages{
				pages: map[string]managerrecommend.Page{"topic/Topic": subject},
				tasks: []managerrecommend.Page{work},
			}
			decision := decide(managerrecommend.TierTopic, "Topic", pages)
			gomega.Expect(decision.State).To(gomega.Equal(managerrecommend.StateDefer))
			gomega.Expect(decision.Defer.Date).To(gomega.Equal("2027-02-01"))
		})
	})
})
