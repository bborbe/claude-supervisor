// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escalationmanager

import (
	"context"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// These are plain tests, not Ginkgo specs: the package already has one RunSpecs
// (run_test.go, package escalationmanager_test), and a second one in the same binary
// runs the whole global registry twice.

func seamInputs(registry fleetboard.Registry) Inputs {
	return Inputs{
		Registry:   func() (fleetboard.Registry, bool) { return registry, true },
		VaultIndex: func() *fleetboard.VaultIndex { return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}) },
		Colours:    func() map[string]string { return map[string]string{} },
		LoopSlugs:  func() map[string]bool { return map[string]bool{} },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.Index{} },
	}
}

func TestResolveManyBuildsGroupingOnce(t *testing.T) {
	builds := 0
	original := buildGrouping
	originalChain := managerOnChain
	defer func() {
		buildGrouping = original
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
	if err != nil {
		t.Fatalf("ResolveMany: %v", err)
	}
	if builds != 1 {
		t.Fatalf("grouping built %d times, want 1", builds)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if results["A"].Manager != "Some Goal Manager" {
		t.Fatalf("results[A].Manager = %q", results["A"].Manager)
	}
}

func TestResolveManagerWithNoRegistryNameErrors(t *testing.T) {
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
	if err == nil {
		t.Fatal("expected an error for a manager session with no registry name")
	}
	if err.Error() != "manager session abc123 carries no registry name" {
		t.Fatalf("error = %q", err.Error())
	}
}
