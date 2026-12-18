// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escalationmanager_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

func TestEscalationManager(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "escalation-manager suite")
}

// inputsFor builds the five reads from an already-built registry and vault index.
func inputsFor(registry fleetboard.Registry, index *fleetboard.VaultIndex) escalationmanager.Inputs {
	return escalationmanager.Inputs{
		Registry:   func() (fleetboard.Registry, bool) { return registry, true },
		VaultIndex: func() *fleetboard.VaultIndex { return index },
		Colours:    func() map[string]string { return map[string]string{} },
		LoopSlugs:  func() map[string]bool { return map[string]bool{} },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.Index{} },
	}
}

var _ = ginkgo.Describe("escalation-manager", func() {
	ginkgo.It("resolves a live manager through the chain", func() {
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Goals:      []string{"Some Goal"},
			TaskTitles: []string{"T"},
			TaskGoals:  map[string][]string{"t": {"Some Goal"}},
		})
		registry := fleetboard.Registry{
			"abc123": {Name: "Some Goal Manager"},
		}

		result, err := escalationmanager.Resolve(
			context.Background(), inputsFor(registry, index), "T")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result.Manager).To(gomega.Equal("Some Goal Manager"))
		gomega.Expect(result.Source).To(gomega.Equal(escalationmanager.SourceChain))
	})

	ginkgo.It("renders fleet when no live ancestor resolves", func() {
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			TaskTitles: []string{"T"},
		})
		registry := fleetboard.Registry{
			"abc123": {Name: "x"},
		}

		result, err := escalationmanager.Resolve(
			context.Background(), inputsFor(registry, index), "T")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result.Manager).To(gomega.Equal("fleet"))
		gomega.Expect(result.Source).To(gomega.Equal(escalationmanager.SourceFleet))
	})

	ginkgo.It("returns an error rather than fleet on an unreadable registry", func() {
		inputs := escalationmanager.Inputs{
			Registry:   func() (fleetboard.Registry, bool) { return nil, false },
			VaultIndex: func() *fleetboard.VaultIndex { return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}) },
			Colours:    func() map[string]string { return map[string]string{} },
			LoopSlugs:  func() map[string]bool { return map[string]bool{} },
			TaskIndex:  func() fleetsessions.Index { return fleetsessions.Index{} },
		}

		_, err := escalationmanager.Resolve(context.Background(), inputs, "T")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal("session registry unreadable"))
	})

	ginkgo.It("looks a repeated title up once", func() {
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Goals:      []string{"Some Goal"},
			TaskTitles: []string{"A", "B"},
			TaskGoals:  map[string][]string{"a": {"Some Goal"}, "b": {"Some Goal"}},
		})
		registry := fleetboard.Registry{
			"abc123": {Name: "Some Goal Manager"},
		}

		results, err := escalationmanager.ResolveMany(
			context.Background(), inputsFor(registry, index), []string{"A", "B", "A"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(results).To(gomega.HaveLen(2))
		gomega.Expect(results["A"].Manager).To(gomega.Equal("Some Goal Manager"))
		gomega.Expect(results["B"].Manager).To(gomega.Equal("Some Goal Manager"))
	})

	ginkgo.Describe("CLI", func() {
		run := func(argv ...string) (int, string, string) {
			index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
				Goals:      []string{"Some Goal"},
				TaskTitles: []string{"T"},
				TaskGoals:  map[string][]string{"t": {"Some Goal"}},
			})
			registry := fleetboard.Registry{
				"abc123": {Name: "Some Goal Manager"},
			}
			var stdout, stderr bytes.Buffer
			exit := escalationmanager.RunWithInputs(
				context.Background(), inputsFor(registry, index), argv, &stdout, &stderr)
			return exit, stdout.String(), stderr.String()
		}

		ginkgo.It("prints the manager name", func() {
			exit, stdout, stderr := run("T")
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stdout).To(gomega.Equal("Some Goal Manager\n"))
			gomega.Expect(stderr).To(gomega.BeEmpty())
		})

		ginkgo.It("prints the JSON document with --json", func() {
			exit, stdout, _ := run("--json", "T")
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stdout).To(gomega.Equal(
				"{\"manager\": \"Some Goal Manager\", \"source\": \"chain\"}\n"))
		})

		ginkgo.It("accepts --json after the title", func() {
			exit, stdout, _ := run("T", "--json")
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stdout).To(gomega.Equal(
				"{\"manager\": \"Some Goal Manager\", \"source\": \"chain\"}\n"))
		})

		ginkgo.It("refuses a missing task title", func() {
			exit, stdout, stderr := run()
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stdout).To(gomega.BeEmpty())
			gomega.Expect(stderr).To(gomega.ContainSubstring(
				"the following arguments are required: task_title"))
		})

		ginkgo.It("refuses an unknown flag", func() {
			exit, _, stderr := run("--bogus", "T")
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --bogus"))
		})

		ginkgo.It("refuses an extra positional", func() {
			exit, _, stderr := run("T", "extra")
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: extra"))
		})

		ginkgo.It("prints usage on -h", func() {
			exit, stdout, stderr := run("-h")
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stdout).To(gomega.ContainSubstring("usage: escalation-manager"))
			gomega.Expect(stderr).To(gomega.BeEmpty())
		})

		ginkgo.It("exits non-zero on a failed read", func() {
			inputs := escalationmanager.Inputs{
				Registry:   func() (fleetboard.Registry, bool) { return nil, false },
				VaultIndex: func() *fleetboard.VaultIndex { return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}) },
				Colours:    func() map[string]string { return map[string]string{} },
				LoopSlugs:  func() map[string]bool { return map[string]bool{} },
				TaskIndex:  func() fleetsessions.Index { return fleetsessions.Index{} },
			}
			var stdout, stderr bytes.Buffer
			exit := escalationmanager.RunWithInputs(
				context.Background(), inputs, []string{"T"}, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
			gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
				"escalation-manager: session registry unreadable — the manager is UNKNOWN, not `fleet`"))
		})
	})
})
