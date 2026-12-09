// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapline

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The tick-86 target and a live control, so the probe pins BOTH directions.
const (
	absentID = "99058101-0000-4000-8000-000000000001"
	liveID   = "5384b63b-07b5-45d7-ad60-d78d0e4d3b87"
)

// reapFlags are the flags the documented invocation must name.
var reapFlags = []string{"--task", "--session", "--liveness"}

// agentText reads the drive leg's documentation.
func agentText() string {
	body, err := os.ReadFile(filepath.Join("..", "..", "agents", "goal-drive.md"))
	gomega.Expect(err).To(gomega.BeNil())
	return string(body)
}

// documentedInvocation returns the one line that runs the producer, or "".
//
// All three flags must sit on the same line: a prose line that merely names
// `--liveness` beside the command is not an invocation, and matching it would
// make this lockstep pass on a file that documents no runnable command.
func documentedInvocation() string {
	for _, line := range strings.Split(agentText(), "\n") {
		if !strings.Contains(line, "claude-wrapper reap-line") {
			continue
		}
		all := true
		for _, flag := range reapFlags {
			if !strings.Contains(line, flag) {
				all = false
				break
			}
		}
		if all {
			return line
		}
	}
	return ""
}

// runReap executes the producer with the documented flags.
func runReap(liveness, session string) (string, int) {
	var stdout, stderr bytes.Buffer
	code := RunCLI(&stdout, &stderr, []string{
		"--task", "T", "--session", session, "--liveness", liveness,
	}, pinnedNow)
	return stdout.String(), code
}

var _ = ginkgo.Describe("documented reap invocation", func() {
	ginkgo.It("names the producer and the moot render", func() {
		text := agentText()
		gomega.Expect(text).To(gomega.ContainSubstring("claude-wrapper reap-line"))
		gomega.Expect(text).To(gomega.ContainSubstring(Moot))
	})

	ginkgo.It("carries the three flags the producer takes", func() {
		line := documentedInvocation()
		gomega.Expect(line).NotTo(gomega.BeEmpty(), "no reap-line invocation documented in agents/goal-drive.md")
		for _, flag := range reapFlags {
			gomega.Expect(line).To(gomega.ContainSubstring(flag))
		}
	})

	ginkgo.It("is executable for an absent recipient", func() {
		gomega.Expect(documentedInvocation()).NotTo(gomega.BeEmpty())
		out, code := runReap(LivenessAbsent, absentID)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(Moot))
		gomega.Expect(out).NotTo(gomega.ContainSubstring("SendMessage"))
	})

	ginkgo.It("is executable for a live recipient", func() {
		// The live control: a producer that dropped every reap would pass the
		// absent probe and fail here.
		gomega.Expect(documentedInvocation()).NotTo(gomega.BeEmpty())
		out, code := runReap(LivenessLive, liveID)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out).To(gomega.ContainSubstring("SendMessage"))
		gomega.Expect(out).To(gomega.ContainSubstring(liveID))
	})
})
