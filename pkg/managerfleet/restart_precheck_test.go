// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("restart precheck", func() {
	const sid = "616a52dd-0000-4000-8000-000000000001"

	ginkgo.Describe("Refuse", func() {
		ginkgo.It("puts the token on the first line and returns exit 1", func() {
			var buf bytes.Buffer
			code := managerfleet.Refuse(&buf, "dirty-worktree", "the worktree has 2 tracked change(s)")

			gomega.Expect(code).To(gomega.Equal(1))
			lines := strings.Split(buf.String(), "\n")
			// The first line is the contract commands/restart.md branches on.
			gomega.Expect(lines[0]).To(gomega.Equal("dirty-worktree"))
			gomega.Expect(lines[1]).To(gomega.ContainSubstring("❌ dirty-worktree: the worktree"))
		})
	})

	ginkgo.Describe("ParsePidForSession", func() {
		ginkgo.It("returns the claude pid carrying --resume <sid>", func() {
			out := "  1234 /bin/zsh -c claude --resume " + sid + "\n" +
				"  5678 /usr/local/bin/claude --resume " + sid + "\n"

			pid, ok := managerfleet.ParsePidForSession(out, sid)

			// The wrapper bash matches too; only the claude process is the session.
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(pid).To(gomega.Equal(5678))
		})

		ginkgo.It("returns false for a session nothing resumed", func() {
			out := "  5678 /usr/local/bin/claude --resume 0000aaaa-0000-4000-8000-000000000002\n"

			_, ok := managerfleet.ParsePidForSession(out, sid)

			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("never invents a pid from a wrapper process alone", func() {
			out := "  1234 /bin/zsh -c claude --resume " + sid + "\n"

			_, ok := managerfleet.ParsePidForSession(out, sid)

			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("CwdFromTranscript", func() {
		var root string

		ginkgo.BeforeEach(func() {
			root = ginkgo.GinkgoT().TempDir()
		})

		ginkgo.It("returns the cwd recorded in the first transcript line", func() {
			dir := filepath.Join(root, "-Users-bborbe-vault")
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
			body := `{"cwd":"/Users/bborbe/Documents/Obsidian/private-personal"}` + "\n" +
				`{"cwd":"/somewhere/else"}` + "\n"
			gomega.Expect(os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(body), 0o644)).
				To(gomega.Succeed())

			cwd := managerfleet.CwdFromTranscript(root, sid)

			gomega.Expect(cwd).To(gomega.Equal("/Users/bborbe/Documents/Obsidian/private-personal"))
		})

		ginkgo.It("returns the empty string when the transcript is absent", func() {
			cwd := managerfleet.CwdFromTranscript(root, sid)

			gomega.Expect(cwd).To(gomega.Equal(""))
		})
	})

	ginkgo.Describe("UnregisteredReport", func() {
		const liveWindow = 5 * time.Minute

		ginkgo.It("renders a report for a live session", func() {
			report, ok := managerfleet.UnregisteredReport(
				sid, 30*time.Second, true, liveWindow, 5678, true, "/tmp/wt",
			)

			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(report).To(gomega.ContainSubstring("registry: UNREGISTERED"))
			gomega.Expect(report).To(gomega.ContainSubstring("classification: unregistered-live"))
			gomega.Expect(report).To(gomega.ContainSubstring("pid 5678"))
		})

		ginkgo.It("renders nothing for a stale session", func() {
			_, ok := managerfleet.UnregisteredReport(
				sid, liveWindow+time.Second, true, liveWindow, 5678, true, "/tmp/wt",
			)

			// A false LIVE would authorise a restart onto a dead session.
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("renders nothing when the age is unknown", func() {
			_, ok := managerfleet.UnregisteredReport(sid, 0, false, liveWindow, 0, false, "")

			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RenderReport", func() {
		var in managerfleet.ReportInput

		ginkgo.BeforeEach(func() {
			in = managerfleet.ReportInput{
				SessionID:  sid,
				PID:        5678,
				Name:       "worker",
				Status:     "busy",
				Kind:       "worker",
				CWD:        "/tmp/wt",
				Verdict:    managerfleet.WorktreeClean,
				Age:        30 * time.Second,
				AgeKnown:   true,
				LiveWindow: 5 * time.Minute,
				Closer:     "nothing",
				Branch:     managerfleet.CloseMidWork,
			}
		})

		ginkgo.It("refuses a solo dirty worktree", func() {
			in.Verdict = managerfleet.WorktreeDirty
			in.Tracked = []string{" M a.go", " M b.go"}
			in.Occupants = 0

			report, token := managerfleet.RenderReport(in)

			gomega.Expect(token).To(gomega.Equal("dirty-worktree"))
			gomega.Expect(report).To(gomega.ContainSubstring("worktree: dirty (2 tracked)"))
			gomega.Expect(report).To(gomega.ContainSubstring(" M a.go"))
		})

		ginkgo.It("does not refuse when another live session shares the worktree", func() {
			in.Verdict = managerfleet.WorktreeDirty
			in.Tracked = []string{" M a.go"}
			in.Occupants = 2

			report, token := managerfleet.RenderReport(in)

			gomega.Expect(token).To(gomega.Equal(""))
			gomega.Expect(report).To(gomega.ContainSubstring("occupants: 2 other live session(s)"))
		})

		ginkgo.It("carries the classification line the CLI branches on", func() {
			report, token := managerfleet.RenderReport(in)

			gomega.Expect(token).To(gomega.Equal(""))
			gomega.Expect(report).To(gomega.ContainSubstring("classification: mid-work"))
			gomega.Expect(report).To(gomega.ContainSubstring("transcript: 30s ago (fresh, LIVE_WINDOW 300s)"))
		})

		ginkgo.It("renders an absent transcript rather than casting it", func() {
			in.AgeKnown = false
			in.Branch = managerfleet.CloseUndetermined

			report, _ := managerfleet.RenderReport(in)

			gomega.Expect(report).To(gomega.ContainSubstring("transcript: absent (absent, LIVE_WINDOW 300s)"))
			gomega.Expect(report).To(gomega.ContainSubstring("classification: undetermined"))
		})
	})
})
