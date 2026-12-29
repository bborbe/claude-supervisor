// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flagged reopen prompt", func() {
	ginkgo.Context("a task row", func() {
		ginkgo.It("puts the readiness gate before the work command", func() {
			prompt := reopenPrompt(FlaggedRow{Kind: "task", Name: "Some Task"})

			gomega.Expect(prompt).To(gomega.HavePrefix("FIRST STEP — readiness gate"))
			gomega.Expect(prompt).To(gomega.ContainSubstring(`/vault-cli:work-on-task "Some Task"`))
			gomega.Expect(prompt).To(gomega.ContainSubstring("READINESS:"))
			// The gate must come FIRST: measured 2026-11-18, a trailing gate let the
			// chained work-on-task consume the turn, so the worker stopped at planning
			// and printed the gaps instead of posting the card the gate requires.
			gomega.Expect(strings.Index(prompt, "FIRST STEP")).
				To(gomega.BeNumerically("<", strings.Index(prompt, "/vault-cli:work-on-task")))
			gomega.Expect(prompt).To(gomega.ContainSubstring("Do NOT run the command below"))
		})
	})

	ginkgo.Context("a goal or topic row", func() {
		ginkgo.It("has no headless worker prompt — it opens a manager tab instead", func() {
			gomega.Expect(reopenPrompt(FlaggedRow{Kind: "goal", Name: "Some Goal"})).To(gomega.BeEmpty())
			gomega.Expect(reopenPrompt(FlaggedRow{Kind: "topic", Name: "Some Topic"})).To(gomega.BeEmpty())
		})
	})

	ginkgo.Context("an operator-flagged task row", func() {
		ginkgo.It("carries the gaps instead of carding — the flag is the approval", func() {
			prompt := reopenPrompt(FlaggedRow{
				Kind: "task", Name: "Some Task", FlagSetBy: "operator",
			})

			gomega.Expect(prompt).To(gomega.ContainSubstring("do NOT post a card and do NOT stop"))
			gomega.Expect(prompt).To(gomega.ContainSubstring("carrying the probe's gap bullets"))
			gomega.Expect(prompt).NotTo(gomega.ContainSubstring("Do NOT run the command below"))
			gomega.Expect(prompt).To(gomega.ContainSubstring(`/vault-cli:work-on-task "Some Task"`))
		})

		ginkgo.It("treats a legacy flag the same way", func() {
			prompt := reopenPrompt(FlaggedRow{
				Kind: "task", Name: "Some Task", FlagSetBy: "legacy",
			})

			gomega.Expect(prompt).To(gomega.ContainSubstring("do NOT post a card and do NOT stop"))
		})
	})

	ginkgo.Context("an agent-flagged task row", func() {
		ginkgo.It("keeps the strict gate — an agent-set flag is not an approval", func() {
			prompt := reopenPrompt(FlaggedRow{
				Kind: "task", Name: "Some Task", FlagSetBy: "agent",
			})

			gomega.Expect(prompt).To(gomega.ContainSubstring("Do NOT run the command below"))
			gomega.Expect(prompt).NotTo(gomega.ContainSubstring("do NOT post a card"))
		})
	})
})

var _ = ginkgo.Describe("flagged reopen routes by role through the open decision", func() {
	ginkgo.It("opens an agent row headless even when its stored mode is interactive", func() {
		f := newOpenExecutorFixture()
		writeOpenPage(f.dir, openTaskTestFolder, "T", "role: agent", "mode: interactive")
		reopener := &flaggedReopener{Executor: f.executor}

		err := reopener.Reopen(context.Background(), FlaggedRow{
			Kind: "task", Vault: "v1", Name: "T", Role: RoleAgent, Mode: SpawnModeInteractive,
		})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(f.headless.requests).To(gomega.HaveLen(1))
		gomega.Expect(f.tabOpener.requests).To(gomega.BeEmpty())
	})

	ginkgo.It("opens a human row as a tab", func() {
		f := newOpenExecutorFixture()
		writeOpenPage(f.dir, openTaskTestFolder, "T", "role: human")
		reopener := &flaggedReopener{Executor: f.executor}

		err := reopener.Reopen(context.Background(), FlaggedRow{
			Kind: "task", Vault: "v1", Name: "T", Role: RoleHuman, Mode: SpawnModeInteractive,
		})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(f.tabOpener.requests).To(gomega.HaveLen(1))
		gomega.Expect(f.tabOpener.requests[0].WindowID).To(gomega.Equal(12))
		gomega.Expect(f.headless.requests).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a tab whose start command never landed as a failure, not opened", func() {
		f := newOpenExecutorFixture()
		writeOpenPage(f.dir, openTaskTestFolder, "T", "role: human")
		f.tabOpener.result = OpenTabResult{
			StartFailed: true,
			Note:        "start command \"cmd\" not sent: pane 9 never showed the message as submitted",
		}
		reopener := &flaggedReopener{Executor: f.executor}

		err := reopener.Reopen(context.Background(), FlaggedRow{
			Kind: "task", Vault: "v1", Name: "T", Role: RoleHuman, Mode: SpawnModeInteractive,
		})

		// The tab opened, but its first turn never ran: the row is a failure the
		// tick records (broken), never silently "opened".
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(OpenReasonStartFailed))
		gomega.Expect(f.tabOpener.requests).To(gomega.HaveLen(1))
	})
})

var _ = ginkgo.Describe("resume-no-transcript", func() {
	cwd := "/Users/bborbe/vaults/private-personal"
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)

	ginkgo.It("resumes when the stamped session has a transcript", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, slug), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, slug, "sid-1.jsonl"), []byte("{}\n"), 0o600,
		)).To(gomega.Succeed())

		r := &flaggedReopener{ProjectsDir: dir}

		gomega.Expect(r.resumableSessionID(
			FlaggedRow{Kind: "task", Name: "T", SessionID: "sid-1"}, cwd,
		)).To(gomega.Equal("sid-1"))
	})

	ginkgo.It("re-creates when the stamped session has no transcript", func() {
		// No file written under the projects dir: the stamp points at a
		// conversation that does not exist, so the row must be created fresh.
		r := &flaggedReopener{ProjectsDir: ginkgo.GinkgoT().TempDir()}

		gomega.Expect(r.resumableSessionID(
			FlaggedRow{Kind: "task", Name: "T", SessionID: "sid-missing"}, cwd,
		)).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a row with no session id on the create path", func() {
		r := &flaggedReopener{ProjectsDir: ginkgo.GinkgoT().TempDir()}

		gomega.Expect(r.resumableSessionID(
			FlaggedRow{Kind: "task", Name: "T"}, cwd,
		)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("readiness gate by task phase", func() {
	const workCmd = `/vault-cli:work-on-task "Some Task"`

	// bothPrompts returns the two prompts a task row gets: the reopen prompt and
	// the open-decision work command built from openRowFor. Both call sites must
	// agree about the phase.
	bothPrompts := func(row FlaggedRow) (string, string) {
		return reopenPrompt(row), workCommand(openRowFor(row, false))
	}

	ginkgo.DescribeTable("an in-flight phase skips the readiness gate",
		func(phase, flagSetBy string) {
			row := FlaggedRow{
				Kind: "task", Name: "Some Task", Phase: phase, FlagSetBy: flagSetBy,
			}
			reopen, work := bothPrompts(row)

			for _, prompt := range []string{reopen, work} {
				gomega.Expect(prompt).To(gomega.Equal(workCmd))
				gomega.Expect(strings.Count(prompt, "/vault-cli:work-on-task")).To(gomega.Equal(1))
				gomega.Expect(prompt).NotTo(gomega.ContainSubstring(readinessGatePreamble))
				gomega.Expect(prompt).NotTo(gomega.ContainSubstring("FIRST STEP"))
				gomega.Expect(prompt).NotTo(gomega.ContainSubstring("READINESS:"))
			}
		},
		ginkgo.Entry("execution, operator-flagged", "execution", "operator"),
		ginkgo.Entry("ai_review, operator-flagged", "ai_review", "operator"),
		ginkgo.Entry("human_review, operator-flagged", "human_review", "operator"),
		ginkgo.Entry("execution, agent-flagged", "execution", "agent"),
		ginkgo.Entry("ai_review, agent-flagged", "ai_review", "agent"),
		ginkgo.Entry("human_review, agent-flagged", "human_review", "agent"),
	)

	ginkgo.DescribeTable("a not-yet-started phase keeps the readiness gate",
		func(phase, flagSetBy, wantArm string) {
			row := FlaggedRow{
				Kind: "task", Name: "Some Task", Phase: phase, FlagSetBy: flagSetBy,
			}
			reopen, work := bothPrompts(row)

			for _, prompt := range []string{reopen, work} {
				gomega.Expect(prompt).To(gomega.HavePrefix(readinessGatePreamble))
				gomega.Expect(prompt).To(gomega.ContainSubstring(wantArm))
				gomega.Expect(prompt).To(gomega.ContainSubstring(workCmd))
				gomega.Expect(strings.Count(prompt, "/vault-cli:work-on-task")).To(gomega.Equal(1))
			}
			if flagSetBy == "operator" {
				gomega.Expect(reopen).To(gomega.ContainSubstring(readinessBelowBarFlagged))
				gomega.Expect(reopen).NotTo(gomega.ContainSubstring(readinessBelowBarStrict))
			} else {
				gomega.Expect(reopen).To(gomega.ContainSubstring(readinessBelowBarStrict))
				gomega.Expect(reopen).NotTo(gomega.ContainSubstring("do NOT post a card"))
			}
		},
		ginkgo.Entry("todo, operator-flagged", "todo", "operator", readinessBelowBarFlagged),
		ginkgo.Entry("planning, operator-flagged", "planning", "operator", readinessBelowBarFlagged),
		ginkgo.Entry("empty phase, operator-flagged", "", "operator", readinessBelowBarFlagged),
		ginkgo.Entry("unreadable phase, operator-flagged", "nonsense", "operator", readinessBelowBarFlagged),
		ginkgo.Entry("todo, agent-flagged", "todo", "agent", readinessBelowBarStrict),
		ginkgo.Entry("planning, agent-flagged", "planning", "agent", readinessBelowBarStrict),
		ginkgo.Entry("empty phase, agent-flagged", "", "agent", readinessBelowBarStrict),
		ginkgo.Entry("unreadable phase, agent-flagged", "nonsense", "agent", readinessBelowBarStrict),
		ginkgo.Entry("planning, unrecorded flag", "planning", "", readinessBelowBarStrict),
	)
})
