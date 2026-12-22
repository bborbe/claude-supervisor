// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// The topic round must DISPATCH its act leg — a router row, not prose. Measured
// 2026-11-24: `commands/topic-drive.md` pointed at `agents/topic-drive-act.md` /
// `agents/goal-drive.md` in prose but its router had no step that dispatched either,
// so the topic round drove no goal at all. The router row is the only thing that makes
// a round read the dispatch, and the step file is the only thing that names the
// sub-agent — both are pinned.

const (
	topicDriveCmdPath   = "../commands/topic-drive.md"
	topicDriveStepPath  = "../commands/steps/topic-drive-act.md"
	topicDriveAgentPath = "../agents/topic-drive-act.md"
)

func readRepoFile(path string) string {
	body, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(body)
}

var _ = ginkgo.Describe("commands/topic-drive.md dispatches its act leg", func() {
	ginkgo.It("names the drive step in its single router row 5", func() {
		var rows []string
		for _, line := range strings.Split(readRepoFile(topicDriveCmdPath), "\n") {
			if strings.HasPrefix(line, "| 5 |") {
				rows = append(rows, line)
			}
		}
		gomega.Expect(rows).To(gomega.HaveLen(1), "the router has no single row 5: %v", rows)
		gomega.Expect(rows[0]).To(gomega.ContainSubstring("topic-drive-act.md"))
	})

	ginkgo.It("dispatches the topic-drive-act agent from the step file", func() {
		gomega.Expect(readRepoFile(topicDriveStepPath)).
			To(gomega.ContainSubstring(`subagent_type: "supervisor:topic-drive-act"`))
	})

	ginkgo.It("has the agent run the goal sweep first to produce the leg's inputs", func() {
		text := readRepoFile(topicDriveAgentPath)
		gomega.Expect(text).To(gomega.ContainSubstring("supervisor:goal-sweep-reader"),
			"the act leg gets no sweep — it has no population to drive")
		gomega.Expect(text).To(gomega.ContainSubstring("--save"))
		gomega.Expect(text).To(gomega.ContainSubstring("--write-payload"))
		gomega.Expect(text).To(gomega.ContainSubstring("--write-buckets"))
		gomega.Expect(text).To(gomega.ContainSubstring("goal-drive"))
	})

	ginkgo.It("records the drive on the topic tier", func() {
		text := readRepoFile(topicDriveStepPath)
		gomega.Expect(text).To(gomega.ContainSubstring("--tier topic"))
		gomega.Expect(text).To(gomega.ContainSubstring("--step drive"))
	})

	ginkgo.It("no longer runs a per-goal keep-alive", func() {
		text := readRepoFile(topicDriveCmdPath)
		gomega.Expect(text).NotTo(gomega.ContainSubstring("--receipt"),
			"the router still runs a per-goal receipt")
		gomega.Expect(text).NotTo(gomega.ContainSubstring("topic-keepalive.py \\\n  --vault"),
			"the router still invokes the retired per-goal keeper")
	})
})

var _ = ginkgo.Describe("the topic act leg asks the chain", func() {
	ginkgo.It("asks the takeover gate rather than calling a resolver directly", func() {
		text := readRepoFile(topicDriveAgentPath)
		gomega.Expect(text).To(gomega.ContainSubstring("claude-wrapper takeover-leg"),
			"the leg never asks the gate")
		gomega.Expect(text).NotTo(gomega.ContainSubstring("`scripts/owner.py --keeper`"),
			"the leg still instructs a direct resolver call")
		gomega.Expect(text).To(gomega.ContainSubstring("keeper_detail"), "the gate's resolver is not named")
		for _, answer := range []string{"`act`", "`hold`", "`waiting`", "`report`"} {
			gomega.Expect(text).To(gomega.ContainSubstring(answer),
				"the leg does not carry the %s answer", answer)
		}
	})

	ginkgo.It("never drives a goal a live goal manager owns", func() {
		text := readRepoFile(topicDriveAgentPath)
		gomega.Expect(text).To(gomega.ContainSubstring("Do not drive it"))
		gomega.Expect(text).To(gomega.ContainSubstring("Kept by goal manager"))
	})

	ginkgo.It("opens no new worker on a takeover", func() {
		text := readRepoFile(topicDriveAgentPath)
		gomega.Expect(text).To(gomega.ContainSubstring("Open no new worker"))
		gomega.Expect(text).To(gomega.ContainSubstring("WAITING"))
		gomega.Expect(text).To(gomega.ContainSubstring("reap the finished ones"))
	})

	ginkgo.It("renders the takeover rows", func() {
		text := readRepoFile(topicDriveAgentPath)
		gomega.Expect(text).To(gomega.ContainSubstring("Waiting\n"))
		gomega.Expect(text).To(gomega.ContainSubstring("Kept by goal manager\n"))
	})
})
