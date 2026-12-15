// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("VaultIndex", func() {
	ginkgo.It("resolves a subject by title, case-insensitively", func() {
		v := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Topics: []string{"Manager Layer"},
			Goals:  []string{"The Fleet Goal"},
		})

		kind, name, ok := v.Subject("manager layer")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(kind).To(gomega.Equal("topic"))
		gomega.Expect(name).To(gomega.Equal("Manager Layer"))

		kind, _, ok = v.Subject("THE FLEET GOAL")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(kind).To(gomega.Equal("goal"))

		_, _, ok = v.Subject("no such page")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("reads a task's goals and managed_by lazily, once", func() {
		calls := 0
		v := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			LoadTask: func(key string) ([]string, string) {
				calls++
				return []string{"Goal One", "Goal Two"}, "Topic X"
			},
		})

		gomega.Expect(v.GoalsOf("Some Task")).To(gomega.Equal([]string{"Goal One", "Goal Two"}))
		m, ok := v.ManagedByOf("Some Task")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(m).To(gomega.Equal("Topic X"))
		gomega.Expect(calls).To(gomega.Equal(1), "one read per task, however many asks")
	})

	ginkgo.It("returns declaring topics alphabetically", func() {
		v := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			GoalTopics: map[string][]string{"the goal": {"Topic B", "Topic A"}},
		})
		gomega.Expect(v.TopicsOf("The Goal")).To(gomega.Equal([]string{"Topic A", "Topic B"}))
	})

	ginkgo.It("returns topics that list a task directly", func() {
		v := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			TaskTopics: map[string][]string{"some task": {"Topic Z"}},
		})
		gomega.Expect(v.TopicsOfTask("Some Task")).To(gomega.Equal([]string{"Topic Z"}))
	})

	ginkgo.It("matches a task file by exact name and by unique prefix, not by a short one", func() {
		v := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			TaskTitles: []string{"A Renamed Task's Session Becomes Unaddressable"},
		})

		gomega.Expect(v.HasTaskFile("⚙ A Renamed Task's Session Becomes Unaddressable")).To(gomega.BeTrue())
		gomega.Expect(v.HasTaskFile("⚙ A Renamed Task's Sess")).To(gomega.BeTrue())
		gomega.Expect(v.HasTaskFile("an")).To(gomega.BeFalse())
		gomega.Expect(v.HasTaskFile("")).To(gomega.BeFalse())
	})
})
