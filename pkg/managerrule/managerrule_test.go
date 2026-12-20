// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrule_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/managerrule"
)

var _ = Describe("manager rule", func() {
	index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
		Topics: []string{"Foo Topic"}, Goals: []string{"Bar Goal"},
	})

	It("resolves root, name and colour arms", func() {
		Expect(managerrule.ManagerArm(map[string]any{"name": "Fleet Manager"}, index)).To(Equal(managerrule.ArmRoot))
		Expect(managerrule.ManagerArm(map[string]any{"name": "Foo Topic Manager"}, index)).To(Equal(managerrule.ArmName))
		Expect(managerrule.ManagerArm(map[string]any{"name": "Bar Goal Manager"}, index)).To(Equal(managerrule.ArmName))
		Expect(managerrule.ManagerArm(map[string]any{"name": "Just A Task"}, index)).To(Equal(managerrule.Arm("")))

		projects := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(projects, "proj"), 0o755)).To(Succeed())
		transcript := filepath.Join(projects, "proj", "s3.jsonl")
		raw, _ := json.Marshal(map[string]any{"type": "agent-color", "agentColor": "orange"})
		Expect(os.WriteFile(transcript, append(raw, '\n'), 0o644)).To(Succeed())
		pink, _ := json.Marshal(map[string]any{"type": "agent-color", "agentColor": "pink"})
		Expect(os.WriteFile(filepath.Join(projects, "proj", "s4.jsonl"), append(pink, '\n'), 0o644)).To(Succeed())
		oldProjects := os.Getenv("CLAUDE_PROJECTS_DIR")
		Expect(os.Setenv("CLAUDE_PROJECTS_DIR", projects)).To(Succeed())
		DeferCleanup(func() { _ = os.Setenv("CLAUDE_PROJECTS_DIR", oldProjects) })
		Expect(managerrule.ManagerArm(map[string]any{"name": "Other Manager", "sessionId": "s3"}, index)).To(Equal(managerrule.ArmColour))
		Expect(managerrule.ManagerArm(map[string]any{"name": "Topic Manager", "sessionId": "s4"}, index)).To(Equal(managerrule.ArmColour))
	})
})
