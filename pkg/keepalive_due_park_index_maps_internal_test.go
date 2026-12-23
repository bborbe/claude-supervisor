// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("DueParkIndex precomputed task maps", func() {
	rows := []VaultAPIRow{
		{Title: "Task", Status: "completed", Vault: "v1", BlockedBy: []string{"[[Other]]"}},
		{Title: "Task", Status: "in_progress", Vault: "v2"},
		{Title: "Task", Status: "next", Vault: "v3"},
		{Title: "Done", Status: "completed", Vault: "v1"},
		{Title: "Done", Status: "aborted", Vault: "v1"},
		{Title: "Other", Status: "completed", Vault: "v1"},
	}

	ginkgo.It("answers the same as the literal scan before and after ensureTaskMaps", func() {
		literal := DueParkIndex{TaskRows: rows, GoalStatus: map[string]string{}}
		built := DueParkIndex{TaskRows: rows, GoalStatus: map[string]string{}}
		built.ensureTaskMaps()
		for _, task := range []string{"Task", "Done", "Other", "Missing"} {
			literalStatus, literalErr := literal.TaskStatus(task)
			builtStatus, builtErr := built.TaskStatus(task)
			gomega.Expect(builtErr).To(gomega.BeNil())
			gomega.Expect(literalErr).To(gomega.BeNil())
			gomega.Expect(builtStatus).To(gomega.Equal(literalStatus))

			literalBlockers, literalErr := literal.Blockers(task)
			builtBlockers, builtErr := built.Blockers(task)
			gomega.Expect(builtErr).To(gomega.BeNil())
			gomega.Expect(literalErr).To(gomega.BeNil())
			gomega.Expect(builtBlockers).To(gomega.Equal(literalBlockers))
		}
		gomega.Expect(mustStatus(built, "Task")).To(gomega.Equal("in_progress"))
		gomega.Expect(mustStatus(built, "Done")).To(gomega.Equal("aborted"))
		gomega.Expect(mustStatus(built, "Missing")).To(gomega.Equal(""))
		gomega.Expect(mustBlockers(built, "Task")).To(gomega.BeEmpty())
	})
})

func mustStatus(index DueParkIndex, task string) string {
	status, err := index.TaskStatus(task)
	gomega.Expect(err).To(gomega.BeNil())
	return status
}

func mustBlockers(index DueParkIndex, task string) []string {
	blockers, err := index.Blockers(task)
	gomega.Expect(err).To(gomega.BeNil())
	return blockers
}
