// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escalationmanager

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// These specs live in the internal package so they can swap the fleetboard seams
// (buildGrouping, managerOnChain). They register into the global Ginkgo suite that
// run_test.go starts — an internal-package spec needs no second RunSpecs.

func seamInputs(registry fleetboard.Registry) Inputs {
	return Inputs{
		Registry:   func() (fleetboard.Registry, bool) { return registry, true },
		VaultIndex: func() *fleetboard.VaultIndex { return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}) },
		Colours:    func() map[string]string { return map[string]string{} },
		LoopSlugs:  func() map[string]bool { return map[string]bool{} },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.Index{} },
	}
}

var _ = ginkgo.Describe("escalation-manager seams", func() {
	ginkgo.It("builds the grouping once for every title", func() {
		builds := 0
		originalBuild := buildGrouping
		originalChain := managerOnChain
		defer func() {
			buildGrouping = originalBuild
			managerOnChain = originalChain
		}()
		buildGrouping = func(
			registry fleetboard.Registry,
			index *fleetboard.VaultIndex,
			colours map[string]string,
			slugs map[string]bool,
			taskTitles map[string][]string,
		) *fleetboard.Grouping {
			builds++
			return fleetboard.BuildGrouping(registry, index, colours, slugs, taskTitles)
		}
		managerOnChain = func(
			goalTitles []string,
			index *fleetboard.VaultIndex,
			roles map[string]fleetboard.Role,
			subjects map[string]fleetboard.Subject,
			managedBy, taskTitle string,
		) string {
			return "abc123"
		}

		results, err := ResolveMany(
			context.Background(),
			seamInputs(fleetboard.Registry{"abc123": {Name: "Some Goal Manager"}}),
			[]string{"A", "B", "A"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(builds).To(gomega.Equal(1))
		gomega.Expect(results).To(gomega.HaveLen(2))
		gomega.Expect(results["A"].Manager).To(gomega.Equal("Some Goal Manager"))
	})

	ginkgo.It("errors when the resolved manager carries no registry name", func() {
		originalChain := managerOnChain
		defer func() { managerOnChain = originalChain }()
		managerOnChain = func(
			goalTitles []string,
			index *fleetboard.VaultIndex,
			roles map[string]fleetboard.Role,
			subjects map[string]fleetboard.Subject,
			managedBy, taskTitle string,
		) string {
			return "abc123"
		}

		_, err := Resolve(context.Background(), seamInputs(fleetboard.Registry{"abc123": {}}), "T")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal("manager session abc123 carries no registry name"))
	})
})
