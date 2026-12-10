// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// routerTable renders a router table with the four-column header the parsers expect.
func routerTable(rows ...string) string {
	lines := []string{"| # | Step | When | File |", "|---|---|---|---|"}
	lines = append(lines, rows...)
	return strings.Join(lines, "\n") + "\n"
}

var _ = ginkgo.Describe("spawn-mode", func() {
	siteBody := func(extra string) string {
		return "Spawn a worker item 6\n`mode: headless`\ninteractive=false\ninteractive=true\n" + extra
	}
	homeBody := "Spawn a worker item 6\n`role: agent` is `headless` always\n" +
		"no longer a mode input\nno sixth, no `etc.`\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		for _, rel := range spawnModeSites {
			writeFixture(root, rel, siteBody(""))
		}
		writeFixture(root, spawnModeHome, homeBody)
	})

	ginkgo.It("passes when every site and the home agree", func() {
		stdout, stderr, code := runCheck(runSpawnMode, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("5 sites reference docs/fleet-surface.md item 6"))
	})

	ginkgo.It("fails a site that never passes interactive=true", func() {
		writeFixture(root, spawnModeSites[0], "Spawn a worker item 6\n`mode: headless`\ninteractive=false\n")
		_, stderr, code := runCheck(runSpawnMode, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("never passes `interactive=true`"))
	})

	ginkgo.It("fails a granted file with no route to the home", func() {
		writeFixture(root, "commands/stray.md",
			"---\nallowed-tools:\n  - mcp__supervisor__spawn_agent\n---\nno anchor here\n")
		_, stderr, code := runCheck(runSpawnMode, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("permits opening a worker"))
	})

	ginkgo.It("fails a home that lost a defining phrase", func() {
		writeFixture(root, spawnModeHome, "Spawn a worker item 6\n`role: agent` is `headless` always\n")
		_, stderr, code := runCheck(runSpawnMode, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer defines it"))
	})
})
var _ = ginkgo.Describe("recording-step", func() {
	block := func(slot string) string {
		return recordingStepMarker + "\n\nwrites " + recordingStepWrites + "\nsee " + recordingStepHome +
			"\n" + slot + "\n\n## Next\n"
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, recordingStepCommands[0], block("before the sweep"))
		writeFixture(root, recordingStepCommands[1], block("before the report"))
		writeFixture(root, "commands/goal-verify.md", "read-only, records nothing\n")
	})

	ginkgo.It("passes when both commands carry the step and the blocks agree", func() {
		stdout, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("2 command(s) carry the step"))
	})

	ginkgo.It("fails a command with no marker", func() {
		writeFixture(root, recordingStepCommands[1], "no step here\n")
		_, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not carry the recording step"))
	})

	ginkgo.It("fails a step that does not name the file it writes", func() {
		writeFixture(root, recordingStepCommands[1],
			recordingStepMarker+"\nsee "+recordingStepHome+"\nbefore the report\n\n## Next\n")
		_, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name the file it writes"))
	})

	ginkgo.It("fails an excluded command that carries the marker", func() {
		writeFixture(root, "commands/goal-verify.md", recordingStepMarker+"\n")
		_, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("excluded by design"))
	})

	ginkgo.It("fails blocks that drift outside the slots", func() {
		writeFixture(root, recordingStepCommands[1], block("a completely different sentence"))
		_, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("its step block differs"))
	})
})
var _ = ginkgo.Describe("handback-keys", func() {
	agentBody := func(required []string) string {
		lines := []string{"# Agent", "", "**Hand-back**", "", "```"}
		for _, k := range required {
			lines = append(lines, k+"=0")
		}
		lines = append(lines, "```", "</output_format>", "")
		return strings.Join(lines, "\n")
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, handbackRouter, "the hand-back reports `blocked` > 0\n")
		writeFixture(root, handbackSweep,
			"# Sweep\n\n**Hand-back**\n\n```\nblocked=0\n```\n</output_format>\n")
		for name, leg := range handbackLegs {
			for _, site := range leg.sites {
				writeFixture(root, site, "dispatch "+name+"\n")
			}
			writeFixture(root, leg.agent, agentBody(leg.required))
		}
	})

	ginkgo.It("passes when the router cells and every leg's hand-back agree", func() {
		stdout, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"handback-keys ok: 1 tested fleet key(s), all emitted by the sweep hand-back; " +
				"3 delegated leg(s) dispatch and emit all 58 required key(s)\n"))
	})

	ginkgo.It("fails a tested key the sweep never emits", func() {
		writeFixture(root, handbackSweep,
			"# Sweep\n\n**Hand-back**\n\n```\nother=0\n```\n</output_format>\n")
		_, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`blocked` is tested by a fleet router When cell"))
	})

	ginkgo.It("fails a leg that drops a required key", func() {
		leg := handbackLegs["supervisor:goal-spawn-reader"]
		writeFixture(root, leg.agent, agentBody(leg.required[1:]))
		_, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`" + leg.required[0] + "=` is required"))
	})

	ginkgo.It("fails a site that no longer dispatches its leg", func() {
		leg := handbackLegs["supervisor:fleet-round"]
		writeFixture(root, leg.sites[0], "reverted to pre-split text\n")
		_, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer dispatches supervisor:fleet-round"))
	})
})

var _ = ginkgo.Describe("batch-5b checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes spawn-mode", func() {
		stdout, stderr, code := runCheck(runSpawnMode, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^  spawn-mode ok: \d+ sites reference docs/fleet-surface\.md item 6 and bind the mode both ways ` +
				`\(` + "`headless`" + `→false, ` + "`interactive`" + `→true\); \d+ new-worker call site\(s\) accounted for\n$`))
	})

	ginkgo.It("passes recording-step", func() {
		stdout, stderr, code := runCheck(runRecordingStep, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^recording-step ok: \d+ command\(s\) carry the step, all reference docs/subject-resolution\.md ` +
				`§ Recording, and the blocks match outside the three enumerated slots \(\d+ excluded by design\)\n$`))
	})

	ginkgo.It("passes handback-keys", func() {
		stdout, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"handback-keys ok: 5 tested fleet key(s), all emitted by the sweep hand-back; " +
				"3 delegated leg(s) dispatch and emit all 58 required key(s)\n"))
	})
})
