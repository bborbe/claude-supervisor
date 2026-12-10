// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// routerTable lives in checks_batch5b_test.go, which this branch stacks on.

var _ = ginkgo.Describe("handback-size", func() {
	agentBody := func(payload string) string {
		return "# Agent\n\n**Hand-back**\n\n```\n" + payload + "\n```\n</output_format>\n"
	}
	runArgs := func(root string, args []string) (string, string, int) {
		var out, errBuf bytes.Buffer
		code := runHandbackSize(root, args, &out, &errBuf)
		return out.String(), errBuf.String(), code
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		for _, leg := range handbackLegs {
			writeFixture(root, leg.agent, agentBody("counts"))
		}
	})

	ginkgo.It("passes when every leg's fence fits the cap", func() {
		stdout, stderr, code := runCheck(runHandbackSize, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"handback-size ok: 3 leg(s) under 1024 B — supervisor:fleet-round=6B, " +
				"supervisor:goal-spawn-reader=6B, supervisor:round-readings-reader=6B\n"))
	})

	ginkgo.It("fails a leg whose fence exceeds the cap", func() {
		writeFixture(root, handbackLegs["supervisor:fleet-round"].agent,
			agentBody(strings.Repeat("x", 1100)))
		_, stderr, code := runCheck(runHandbackSize, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("over its 1024 B cap"))
	})

	ginkgo.It("fails a leg with no hand-back fence", func() {
		writeFixture(root, handbackLegs["supervisor:fleet-round"].agent, "no fence\n")
		_, stderr, code := runCheck(runHandbackSize, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no `**Hand-back**` fenced block"))
	})

	ginkgo.It("measures an emitted transcript and fails an absent hand-back", func() {
		present := filepath.Join(root, "t.jsonl")
		gomega.Expect(os.WriteFile(present,
			[]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"Round 123456 — final verdict"}]}}`+"\n"),
			0o644)).To(gomega.Succeed())
		stdout, stderr, code := runArgs(root, []string{"--transcript", present})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("=30B (emitted)"))

		absent := filepath.Join(root, "a.jsonl")
		gomega.Expect(os.WriteFile(absent,
			[]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"closing remark"}]}}`+"\n"),
			0o644)).To(gomega.Succeed())
		_, stderr, code = runArgs(root, []string{"--transcript", absent})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("an absent hand-back is a failure"))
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

var _ = ginkgo.Describe("batch-5c checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes handback-size", func() {
		stdout, stderr, code := runCheck(runHandbackSize, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^handback-size ok: \d+ leg\(s\) under 1024 B — supervisor:fleet-round=\d+B, ` +
				`supervisor:goal-spawn-reader=\d+B, supervisor:round-readings-reader=\d+B\n$`))
	})

	ginkgo.It("passes handback-keys", func() {
		stdout, stderr, code := runCheck(runHandbackKeys, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"handback-keys ok: 5 tested fleet key(s), all emitted by the sweep hand-back; " +
				"3 delegated leg(s) dispatch and emit all 58 required key(s)\n"))
	})
})
