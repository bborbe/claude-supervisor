// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = Describe("StateKey", func() {
	open := managerfleet.TaskFacts{
		Name: "Open", Status: "in_progress", Phase: "execution",
		DeferDate: "2099-01-01", Class: managerfleet.ClassExternal,
	}
	other := managerfleet.TaskFacts{
		Name: "Other", Status: "next", Phase: "planning", Class: managerfleet.ClassExternal,
	}
	done := managerfleet.TaskFacts{
		Name: "Done", Status: "completed", Phase: "done", Class: managerfleet.ClassTerminal,
	}
	base := []managerfleet.TaskFacts{open, other, done}
	baseKey := managerfleet.StateKey(managerfleet.BucketWaitExternal, base)

	// with returns base with its first task replaced.
	with := func(change func(task *managerfleet.TaskFacts)) []managerfleet.TaskFacts {
		changed := open
		change(&changed)
		return []managerfleet.TaskFacts{changed, other, done}
	}

	It("is a sha256 in hex", func() {
		Expect(baseKey).To(MatchRegexp(`^[0-9a-f]{64}$`))
	})

	DescribeTable("moves when the waiting state moves",
		func(bucket managerfleet.Bucket, tasks []managerfleet.TaskFacts) {
			Expect(managerfleet.StateKey(bucket, tasks)).NotTo(Equal(baseKey))
		},
		Entry("the bucket changes", managerfleet.BucketWaitOperator, base),
		Entry("a task's status changes", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.Status = "hold" })),
		Entry("a task's phase changes", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.Phase = "human_review" })),
		Entry("a task's defer date changes", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.DeferDate = "2099-02-01" })),
		Entry("a task's defer date is cleared", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.DeferDate = "" })),
		Entry("a task is renamed", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.Name = "Opened" })),
		Entry("an open task is filed", managerfleet.BucketWaitExternal,
			append([]managerfleet.TaskFacts{{
				Name: "New", Status: "backlog", Class: managerfleet.ClassExternal,
			}}, base...)),
		Entry("an open task leaves", managerfleet.BucketWaitExternal,
			[]managerfleet.TaskFacts{open, done}),
		// Becoming terminal takes the task out of the hashed set.
		Entry("an open task becomes terminal", managerfleet.BucketWaitExternal,
			with(func(task *managerfleet.TaskFacts) { task.Class = managerfleet.ClassTerminal })),
	)

	DescribeTable("holds still when nothing the manager waits on moved",
		func(tasks []managerfleet.TaskFacts) {
			Expect(managerfleet.StateKey(managerfleet.BucketWaitExternal, tasks)).To(Equal(baseKey))
		},
		Entry("the same tasks again", []managerfleet.TaskFacts{open, other, done}),
		Entry("the tasks in another order", []managerfleet.TaskFacts{done, other, open}),
		// A subject's finished tasks only grow; they must not re-drive a waiting manager.
		Entry("a terminal task is added", []managerfleet.TaskFacts{open, other, done, {
			Name: "Also Done", Status: "aborted", Class: managerfleet.ClassTerminal,
		}}),
		Entry("the terminal tasks are gone", []managerfleet.TaskFacts{open, other}),
		Entry("a terminal task's fields change", []managerfleet.TaskFacts{open, other, {
			Name: "Done", Status: "aborted", Phase: "todo", Class: managerfleet.ClassTerminal,
		}}),
		// Liveness, the gate key and the class among the open classes are not hashed:
		// when they matter they change the bucket, which is.
		Entry("a session comes and goes", with(func(task *managerfleet.TaskFacts) {
			task.Live, task.Parked, task.Key = true, true, "progressing"
		})),
		Entry("an open task changes class", with(func(task *managerfleet.TaskFacts) {
			task.Class = managerfleet.ClassOperator
		})),
	)

	// A separator-joined encoding would let one field's tail read as the next
	// field's head. These two differ only in where the boundary falls.
	It("does not let one field run into the next", func() {
		left := managerfleet.StateKey(managerfleet.BucketWaitExternal,
			[]managerfleet.TaskFacts{{Name: "A", Status: "next", Phase: "planning"}})
		right := managerfleet.StateKey(managerfleet.BucketWaitExternal,
			[]managerfleet.TaskFacts{{Name: "A", Status: "nextplanning", Phase: ""}})
		Expect(left).NotTo(Equal(right))
	})

	It("names the empty state too, differently per bucket", func() {
		empty := managerfleet.StateKey(managerfleet.BucketWaitExternal, nil)
		Expect(empty).To(MatchRegexp(`^[0-9a-f]{64}$`))
		Expect(empty).To(Equal(managerfleet.StateKey(managerfleet.BucketWaitExternal,
			[]managerfleet.TaskFacts{done})))
		Expect(empty).NotTo(Equal(managerfleet.StateKey(managerfleet.BucketWaitOperator, nil)))
	})
})
