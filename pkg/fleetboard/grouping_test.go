// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("BuildGrouping", func() {
	ginkgo.It("makes the Fleet Manager the root manager", func() {
		registry := fleetboard.Registry{"root": {Name: "Fleet Manager"}}
		g := fleetboard.BuildGrouping(registry, fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}), nil, nil, nil)

		gomega.Expect(g.Root).To(gomega.Equal("root"))
		gomega.Expect(g.RoleOf("root")).To(gomega.Equal(fleetboard.RoleManager))
		subject, ok := g.SubjectOf("root")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(subject.Kind).To(gomega.Equal("root"))
	})

	ginkgo.It("makes a name resolving to a topic page a manager", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"m1":   {Name: "Manager Layer Manager"},
		}
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{Topics: []string{"Manager Layer"}})
		g := fleetboard.BuildGrouping(registry, index, nil, nil, nil)

		gomega.Expect(g.RoleOf("m1")).To(gomega.Equal(fleetboard.RoleManager))
		subject, ok := g.SubjectOf("m1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(subject).To(gomega.Equal(fleetboard.Subject{Kind: "topic", Title: "Manager Layer"}))
	})

	ginkgo.It("makes colour alone a manager, even with no resolvable subject", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"m1":   {Name: "Whatever"},
		}
		g := fleetboard.BuildGrouping(
			registry, fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}),
			map[string]string{"m1": "Orange"}, nil, nil,
		)

		gomega.Expect(g.RoleOf("m1")).To(gomega.Equal(fleetboard.RoleManager))
		_, ok := g.SubjectOf("m1")
		gomega.Expect(ok).To(gomega.BeFalse(), "no subject resolved")
	})

	ginkgo.It("makes a pink topic manager colour a manager with no resolvable subject", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"m1":   {Name: "Whatever"},
		}
		g := fleetboard.BuildGrouping(
			registry, fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}),
			map[string]string{"m1": "Pink"}, nil, nil,
		)

		gomega.Expect(g.RoleOf("m1")).To(gomega.Equal(fleetboard.RoleManager))
		_, ok := g.SubjectOf("m1")
		gomega.Expect(ok).To(gomega.BeFalse(), "no subject resolved")
	})

	ginkgo.It("parents a worker to its goal's manager, which wins over the topic", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"tm":   {Name: "Topic A Manager"},
			"gm":   {Name: "Goal One Manager"},
			"w1":   {Name: "Worker One"},
		}
		titles := map[string][]string{"w1": {"Some Task"}}
		// The task's goal chain names Goal One.
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Topics:     []string{"Topic A"},
			Goals:      []string{"Goal One"},
			GoalTopics: map[string][]string{"goal one": {"Topic A"}},
			TaskGoals:  map[string][]string{"some task": {"Goal One"}},
		})

		g := fleetboard.BuildGrouping(registry, index, nil, nil, titles)

		gomega.Expect(g.ParentOf("w1")).To(gomega.Equal("gm"))
	})

	ginkgo.It("lets tier-1 managed_by beat the goals order", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"tm":   {Name: "Topic A Manager"},
			"gm":   {Name: "Goal One Manager"},
			"w1":   {Name: "Worker One"},
		}
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Topics:        []string{"Topic A"},
			Goals:         []string{"Goal One"},
			TaskGoals:     map[string][]string{"some task": {"Goal One"}},
			TaskManagedBy: map[string]string{"some task": "Topic A"},
		})
		titles := map[string][]string{"w1": {"Some Task"}}

		g := fleetboard.BuildGrouping(registry, index, nil, nil, titles)

		gomega.Expect(g.ParentOf("w1")).To(gomega.Equal("tm"), "managed_by is tier 1")
	})

	ginkgo.It("parents a goal-less task directly under its topic's manager", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"tm":   {Name: "Topic A Manager"},
			"w1":   {Name: "Worker One"},
		}
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Topics:     []string{"Topic A"},
			TaskTopics: map[string][]string{"some task": {"Topic A"}},
		})
		titles := map[string][]string{"w1": {"Some Task"}}

		g := fleetboard.BuildGrouping(registry, index, nil, nil, titles)

		gomega.Expect(g.ParentOf("w1")).To(gomega.Equal("tm"))
	})

	ginkgo.It("files a session with no task file as unmanaged, without swallowing a manager", func() {
		registry := fleetboard.Registry{
			"root": {Name: "Fleet Manager"},
			"m1":   {Name: "Manager Layer Manager"},
			"w2":   {Name: "Random Worker"},
		}
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{Topics: []string{"Manager Layer"}})

		g := fleetboard.BuildGrouping(registry, index, nil, nil, nil)

		gomega.Expect(g.RoleOf("w2")).To(gomega.Equal(fleetboard.RoleUnmanaged))
		gomega.Expect(g.ParentOf("w2")).To(gomega.Equal(fleetboard.ParentUnmanaged))
		gomega.Expect(g.RoleOf("m1")).To(gomega.Equal(fleetboard.RoleManager), "rule 4 must not swallow a manager")
	})
})

var _ = ginkgo.Describe("TaskTitleReason", func() {
	ginkgo.It("answers empty when the row has a title", func() {
		gomega.Expect(fleetboard.TaskTitleReason(fleetboard.RoleWorker, []string{"T"})).To(gomega.BeEmpty())
	})

	ginkgo.It("names each distinct absence", func() {
		gomega.Expect(fleetboard.TaskTitleReason(fleetboard.RoleManager, nil)).
			To(gomega.Equal(fleetboard.TaskTitleNoManager))
		gomega.Expect(fleetboard.TaskTitleReason(fleetboard.RoleUnmanaged, nil)).
			To(gomega.Equal(fleetboard.TaskTitleNoTaskFile))
		gomega.Expect(fleetboard.TaskTitleReason(fleetboard.RoleWorker, nil)).
			To(gomega.Equal(fleetboard.TaskTitleNoBinding))
	})
})
