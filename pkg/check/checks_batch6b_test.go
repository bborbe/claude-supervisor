// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// runCheck6bArgs runs a check with its own arguments, for the artifact half.
func runCheck6bArgs(fn Func, root string, args []string) (string, string, int) {
	var stdout, stderr bytes.Buffer
	code := fn(root, args, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

var _ = ginkgo.Describe("drive-nudges-sent", func() {
	var root string

	// staticTree writes the two files the static half reads, with every marker present.
	staticTree := func(r string) {
		writeFixture(r, "commands/steps/drive.md",
			"**Send, from this session.** Every `TO:` line in `REAPS` first, then `NUDGES`, "+
				"then `UNVERIFIABLE NUDGES`.\n\n"+
				"The record is `~/.claude/state/fleet-handback/<round>.sent`.\n\n"+
				"Run `claude-wrapper check drive-nudges-sent --drive <payload>`.\n")
		writeFixture(r, "commands/steps/output-shape.md",
			"Mandatory line: `nudges: drafted <N> · sent <M> · missing <N-M>`\n")
	}

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		staticTree(root)
	})

	ginkgo.It("passes the static contract on the shipped markers", func() {
		stdout, stderr, code := runCheck(runDriveNudgesSent, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-nudges-sent ok: the send order names the unverifiable block, the round writes " +
				"its sent record and runs this check, and output-shape mandates the line (static contract)\n"))
	})

	ginkgo.It("counts a drafted and sent round clean, deduplicating one recipient named twice", func() {
		payload := filepath.Join(root, "2026-11-11T08-51-29Z.drive")
		writeFixture(root, "2026-11-11T08-51-29Z.drive",
			"NUDGES\n  TO: Alpha | revive\n  TO: Beta | revive\n\n"+
				"UNVERIFIABLE NUDGES\n  TO: Alpha | paste into NUDGES\n")
		writeFixture(root, "2026-11-11T08-51-29Z.sent", "Alpha\nsent\tBeta\n")

		stdout, stderr, code := runCheck6bArgs(runDriveNudgesSent, root, []string{"--drive", payload})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("nudges: drafted 2 · sent 2 · missing 0"))
	})

	ginkgo.It("fails a round whose record never touched a drafted line", func() {
		payload := filepath.Join(root, "2026-11-11T08-51-29Z.drive")
		writeFixture(root, "2026-11-11T08-51-29Z.drive", "NUDGES\n  TO: Alpha | revive\n")
		// no .sent at all: the round skipped the send step

		stdout, stderr, code := runCheck6bArgs(runDriveNudgesSent, root, []string{"--drive", payload})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("nudges: drafted 1 · sent 0 · missing 1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("have no sent, closed or skipped entry"))
	})

	ginkgo.It("treats a closed entry as actioned, not as a lost send", func() {
		payload := filepath.Join(root, "r.drive")
		writeFixture(root, "r.drive", "REAPS\n  TO: Gamma | close\n")
		writeFixture(root, "r.sent", "closed\tGamma\n")

		stdout, stderr, code := runCheck6bArgs(runDriveNudgesSent, root, []string{"--drive", payload})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("nudges: drafted 1 · sent 0 · missing 0"))
	})

	ginkgo.It("refuses --sent without --drive rather than passing unmeasured", func() {
		_, stderr, code := runCheck6bArgs(runDriveNudgesSent, root, []string{"--sent", "x.sent"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--sent requires --drive"))
	})

	ginkgo.It("refuses an unknown flag instead of falling through to the static run", func() {
		_, stderr, code := runCheck6bArgs(runDriveNudgesSent, root, []string{"--nope"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unknown flag --nope"))
	})

	ginkgo.It("fails when output-shape stops mandating the line", func() {
		writeFixture(root, "commands/steps/output-shape.md", "no mandate here\n")
		_, stderr, code := runCheck(runDriveNudgesSent, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer mandates"))
	})

	ginkgo.It("fails when the send order drops the unverifiable block", func() {
		writeFixture(root, "commands/steps/drive.md",
			"**Send, from this session.** Every `TO:` line in `REAPS` first.\n\n"+
				"`~/.claude/state/fleet-handback/<round>.sent`\n\n"+
				"`claude-wrapper check drive-nudges-sent`\n")
		_, stderr, code := runCheck(runDriveNudgesSent, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("send order no longer names the `UNVERIFIABLE NUDGES` block"))
	})
})

var _ = ginkgo.Describe("batch-6b checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes drive-nudges-sent", func() {
		stdout, stderr, code := runCheck(runDriveNudgesSent, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-nudges-sent ok: the send order names the unverifiable block, the round writes " +
				"its sent record and runs this check, and output-shape mandates the line (static contract)\n"))
	})

	ginkgo.It("has no scripts/check-drive-nudges-sent.py left to run", func() {
		_, err := os.Stat(filepath.Join(root, "scripts", "check-drive-nudges-sent.py"))
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})
})
