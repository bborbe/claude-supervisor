// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// lateReadyTabClient models a freshly spawned pane whose composer is not drawn
// yet: the first notReadyReads reads show a booting screen, and the composer
// appears on a later read. After the send it confirms the message the way a
// real pane does.
type lateReadyTabClient struct {
	notReadyReads int
	reads         int
	texts         []string
}

func (f *lateReadyTabClient) Spawn(context.Context, TabSpawnOptions) (string, error) {
	return "pane-1", nil
}

func (f *lateReadyTabClient) Activate(context.Context, string) error { return nil }

func (f *lateReadyTabClient) SendText(_ context.Context, _ string, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

func (f *lateReadyTabClient) Text(context.Context, string) (string, error) {
	f.reads++
	if len(f.texts) == 0 {
		if f.reads <= f.notReadyReads {
			return "still booting\n", nil
		}
		return promptGlyph + " \n", nil
	}
	return promptGlyph + " \n" + f.texts[0] + "\n" + promptGlyph + " \n", nil
}

// gonePaneTabClient is a pane the mux no longer knows: every read exits 1 with
// wezterm's "no such pane" stderr — the shape measured 2026-12-31 01:50 on
// panes 240 and 245.
type gonePaneTabClient struct {
	reads int
	texts []string
}

func (f *gonePaneTabClient) Spawn(context.Context, TabSpawnOptions) (string, error) {
	return "pane-1", nil
}

func (f *gonePaneTabClient) Activate(context.Context, string) error { return nil }

func (f *gonePaneTabClient) SendText(_ context.Context, _ string, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

func (f *gonePaneTabClient) Text(context.Context, string) (string, error) {
	f.reads++
	return "", stderrors.New(
		`could not read pane 240: exit status 1: ERROR wezterm > unexpected response ` +
			`Ok(ErrorResponse(ErrorResponse { reason: "Error: no such pane 240" })); terminating`,
	)
}

// deadResumeTabClient is a pane whose `claude --resume` failed: the screen is
// the captured 2026-12-31 01:50 screen of panes 248/249/251 (verbatim, with the
// WezTerm Hold notice the pane showed when its process exited).
type deadResumeTabClient struct {
	reads int
	texts []string
}

func (f *deadResumeTabClient) Spawn(context.Context, TabSpawnOptions) (string, error) {
	return "pane-1", nil
}

func (f *deadResumeTabClient) Activate(context.Context, string) error { return nil }

func (f *deadResumeTabClient) SendText(_ context.Context, _ string, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

func (f *deadResumeTabClient) Text(context.Context, string) (string, error) {
	f.reads++
	return deadResumeScreen, nil
}

const deadResumeScreen = "No conversation found with session ID: 51fda443-afcc-4c1d-8090-9bbfa3c7a118\r\n" +
	"[EOF - dtach terminating]\r\n" +
	"👍 Process \"bash -lc '…cc-private-deepseek --resume …'\" in domain \"local\" completed.\r\n" +
	"This message is shown because \x1b]8;;https://wezterm.org/config/lua/config/exit_behavior.html\x1b\\" +
	"exit_behavior\x1b]8;;\x1b\\=\"Hold\"\r\n"

var _ = ginkgo.Describe("start-command readiness — the 2026-12-31 shapes", func() {
	ginkgo.It("delivers exactly once to a pane whose composer becomes ready late", func() {
		tabs := &lateReadyTabClient{notReadyReads: 3}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(100*time.Millisecond),
			time.Minute,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(tabs.texts).To(gomega.Equal([]string{"hello"}),
			"a late-ready pane must get the start command exactly once")
	})

	ginkgo.It("fails fast with the pane's stderr when the pane is gone", func() {
		tabs := &gonePaneTabClient{}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(100*time.Millisecond),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no such pane 240"),
			"the read's stderr must reach the error, not only `exit status 1`")
		gomega.Expect(tabs.texts).To(gomega.BeEmpty(), "nothing is typed into a gone pane")
		gomega.Expect(tabs.reads).To(gomega.BeNumerically("<=", 3),
			"a gone pane must fail fast instead of burning the whole composer wait")
	})

	ginkgo.It("fails fast with the screen when the resumed session never came up", func() {
		tabs := &deadResumeTabClient{}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(100*time.Millisecond),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("No conversation found with session ID"),
			"the captured screen must reach the error")
		gomega.Expect(tabs.texts).To(gomega.BeEmpty(), "nothing is typed into a dead pane")
		gomega.Expect(tabs.reads).To(gomega.BeNumerically("<=", 3),
			"a dead pane must fail fast instead of waiting the whole composer timeout")
	})

	ginkgo.It("keeps the screen in the timeout error of a pane that never becomes ready", func() {
		tabs := &notReadyTabClient{}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(30*time.Second),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("screen: still booting"),
			"the timeout error must carry the screen so the log names what the pane showed")
	})
})

// deadResumeOpenTabClient is a dead-resume pane that also records the Kill call.
type deadResumeOpenTabClient struct {
	deadResumeTabClient
	killed []string
}

func (f *deadResumeOpenTabClient) Kill(_ context.Context, paneID string) error {
	f.killed = append(f.killed, paneID)
	return nil
}

var _ = ginkgo.Describe("openTabOpener dead-pane start", func() {
	ginkgo.It("reports start-failed and closes the dead tab when the resumed session never came up", func() {
		tabs := &deadResumeOpenTabClient{}
		registry := &fakeRegistry{names: map[string][]string{}}
		ledger := &fakeLedger{}
		opener := newOpenTabTestOpener(
			steppingClockEvery(100*time.Millisecond), tabs, registry, nil, ledger, openScripts(),
		)

		result, err := opener.Open(context.Background(), OpenTabRequest{
			Kind:    OpenKindGoal,
			Role:    RoleManager,
			Subject: "G",
			Resume:  "1b6a7c3e-0000-4000-8000-000000000003",
			Vault: Vault{
				Name: "private-personal", Path: "/vault", ManagerLauncher: testManagerLauncher(),
			},
		})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.StartFailed).To(gomega.BeTrue())
		gomega.Expect(result.Note).To(gomega.ContainSubstring("No conversation found with session ID"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
		gomega.Expect(tabs.killed).To(gomega.Equal([]string{"pane-1"}),
			"the dead tab must be closed so repeated failed ticks leave at most one tab")
	})
})

var _ = ginkgo.Describe("tabClient.Text", func() {
	ginkgo.It("carries the CLI's stderr in the read error", func() {
		dir := ginkgo.GinkgoT().TempDir()
		stubPath := filepath.Join(dir, "wezterm")
		script := "#!/bin/sh\n" +
			"echo 'ERROR wezterm > unexpected response Ok(ErrorResponse(ErrorResponse " +
			"{ reason: \"Error: no such pane 240\" })); terminating' >&2\n" +
			"exit 1\n"
		gomega.Expect(os.WriteFile(stubPath, []byte(script), 0o700)).To(gomega.Succeed())
		client := newTabClientWithSubmitDelay(stubPath, 0)

		_, err := client.Text(context.Background(), "240")

		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no such pane 240"),
			"stderr is captured by exec.Output() and must be surfaced, not dropped")
	})
})

var _ = ginkgo.Describe("tabClient.Kill", func() {
	ginkgo.It("closes the pane with wezterm's kill-pane", func() {
		dir := ginkgo.GinkgoT().TempDir()
		logPath := filepath.Join(dir, "argv.log")
		stubPath := filepath.Join(dir, "wezterm")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' \"$*\" >> '" + logPath + "'\n"
		gomega.Expect(os.WriteFile(stubPath, []byte(script), 0o700)).To(gomega.Succeed())
		client := newTabClientWithSubmitDelay(stubPath, 0)
		closer, ok := client.(paneCloser)
		gomega.Expect(ok).To(gomega.BeTrue(), "the wezterm tab client must be able to close a dead pane")

		err := closer.Kill(context.Background(), "240")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		raw, readErr := os.ReadFile(logPath)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.TrimSpace(string(raw))).To(gomega.Equal("cli kill-pane --pane-id 240"))
	})
})

var _ = ginkgo.Describe("stale recorded session fallback", func() {
	ginkgo.It("creates fresh when the recorded session has no transcript", func() {
		facts := taskFacts(map[string]string{"claude_session_id": openTestUUID})
		facts.TranscriptExists = func(string) bool { return false }

		decision := DecideOpen(facts)

		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchCreate))
		gomega.Expect(decision.Resume).To(gomega.BeEmpty())
		gomega.Expect(decision.StaleSessionID).To(gomega.Equal(openTestUUID))
	})

	ginkgo.It("still resumes when the recorded session has a transcript", func() {
		facts := taskFacts(map[string]string{"claude_session_id": openTestUUID})
		facts.TranscriptExists = func(string) bool { return true }

		decision := DecideOpen(facts)

		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchResume))
		gomega.Expect(decision.Resume).To(gomega.Equal(openTestUUID))
		gomega.Expect(decision.StaleSessionID).To(gomega.BeEmpty())
	})

	ginkgo.It("stamps the new session over the stale id the open abandoned", func() {
		const (
			staleID   = "11111111-2222-4333-8444-555555555555"
			sessionID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		)
		runner := &goalBindRunner{owner: staleID}
		binder := NewVaultCLIPageBinder(runner)
		request := OpenTabRequest{
			Kind:             OpenKindGoal,
			Role:             "manager",
			Subject:          "Some Goal",
			PagePath:         "/vault/24 Goals/Some Goal.md",
			Vault:            Vault{Name: "test-vault"},
			ReplaceSessionID: staleID,
		}

		bind, err := binder.BindOpenedPage(context.Background(), request, sessionID)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(bind).NotTo(gomega.BeNil())
		gomega.Expect(bind.Action).To(gomega.Equal(OpenBindStamped))
		gomega.Expect(runner.countSub("set")).To(gomega.Equal(1),
			"the stale id must be replaced so the next tick sees the live session")
	})

	ginkgo.It("leaves a different foreign owner intact", func() {
		runner := &goalBindRunner{owner: "11111111-2222-4333-8444-555555555555"}
		binder := NewVaultCLIPageBinder(runner)
		request := OpenTabRequest{
			Kind:             OpenKindGoal,
			Role:             "manager",
			Subject:          "Some Goal",
			PagePath:         "/vault/24 Goals/Some Goal.md",
			Vault:            Vault{Name: "test-vault"},
			ReplaceSessionID: "99999999-2222-4333-8444-555555555555",
		}

		bind, err := binder.BindOpenedPage(
			context.Background(), request, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(bind.Action).To(gomega.Equal(OpenBindAppended))
		gomega.Expect(runner.countSub("set")).To(gomega.Equal(0),
			"a foreign owner other than the stale id must never be overwritten")
	})
})

var _ = ginkgo.Describe("open executor stale-session fallback", func() {
	ginkgo.It("creates a goal fresh and hands the stale id to the page bind", func() {
		f := newOpenExecutorFixture()
		id := openExecTestUUID(41)
		writeOpenPage(f.dir, openGoalTestFolder, "G", "claude_session_id: "+id)
		deps := f.deps()
		deps.TranscriptExists = func(string) bool { return false }
		f.executor = NewOpenExecutor(deps)

		verdict := f.executor.OpenRequest(
			context.Background(),
			[]OpenRow{{Kind: OpenKindGoal, Vault: "v1", Name: "G"}},
			"caller-1",
		)[0]

		gomega.Expect(verdict.Branch).To(gomega.Equal(OpenBranchCreate),
			"a recorded session with no transcript must not be resumed")
		gomega.Expect(f.tabOpener.requests).To(gomega.HaveLen(1))
		gomega.Expect(f.tabOpener.requests[0].Resume).To(gomega.BeEmpty())
		gomega.Expect(f.tabOpener.requests[0].ReplaceSessionID).To(gomega.Equal(id),
			"the stale id must reach the page bind so it is replaced by the new session")
	})
})

var _ = ginkgo.Describe("dead pane markers are anchored, never substrings", func() {
	ginkgo.It("does not call a live pane dead whose scrollback merely quotes a marker", func() {
		screen := "worker read: No conversation found with session ID is what the CLI prints\n" +
			"and the log said This message is shown because exit_behavior=\"Hold\" earlier\n" +
			"❯ some typed text\n"
		gomega.Expect(deadPaneLine(screen)).To(gomega.BeEmpty())
		gomega.Expect(ComposerReady(screen)).To(gomega.BeFalse())
	})

	ginkgo.It("still recognises the anchored notices", func() {
		gomega.Expect(deadPaneLine("No conversation found with session ID: x\n")).NotTo(gomega.BeEmpty())
		gomega.Expect(deadPaneLine("This message is shown because exit_behavior=\"Hold\"\n")).NotTo(gomega.BeEmpty())
		gomega.Expect(deadPaneLine("[EOF - dtach terminating]\n")).NotTo(gomega.BeEmpty())
		gomega.Expect(deadPaneLine("⚠️ Process \"bash -lc 'x'\" in domain \"local\" didn't exit cleanly\n")).NotTo(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("dead pane wins over a retained composer line", func() {
	ginkgo.It("fails fast and types nothing when a dead screen also shows an empty composer", func() {
		tabs := &deadWithComposerTabClient{}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(100*time.Millisecond),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("No conversation found with session ID"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty(),
			"a dead pane must not be typed into just because a stale frame shows an empty composer")
	})
})

// deadWithComposerTabClient is a held dead pane whose last TUI frame still
// carries an empty composer line.
type deadWithComposerTabClient struct {
	deadResumeTabClient
}

func (f *deadWithComposerTabClient) Text(context.Context, string) (string, error) {
	return deadResumeScreen + promptGlyph + " \n", nil
}

var _ = ginkgo.Describe("a topic row keeps resume when its recorded session has no transcript", func() {
	ginkgo.It("does not take the create fallback, which would loop without a page bind", func() {
		facts := factsFor(OpenKindTopic, "T", map[string]string{"claude_session_id": openTestUUID})
		facts.TranscriptExists = func(string) bool { return false }

		decision := DecideOpen(facts)

		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchResume))
		gomega.Expect(decision.Resume).To(gomega.Equal(openTestUUID))
		gomega.Expect(decision.StaleSessionID).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("stale recorded session with a live goal manager", func() {
	ginkgo.It("jumps to the live manager instead of creating a duplicate", func() {
		const liveManager = "11111111-2222-4333-8444-555555555555"
		facts := factsFor(OpenKindGoal, "G", map[string]string{"claude_session_id": openTestUUID})
		facts.TranscriptExists = func(string) bool { return false }
		facts.Live = []OpenLiveEntry{{PID: 9, SessionID: liveManager, Name: "g manager"}}
		facts.PaneFor = func(int) string { return "p9" }

		decision := DecideOpen(facts)

		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchJump))
		gomega.Expect(decision.Verdict.SessionID).To(gomega.Equal(liveManager))
		gomega.Expect(decision.StaleSessionID).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("TranscriptExists fails open", func() {
	ginkgo.It("reports true when the projects root cannot be read", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "missing")
		gomega.Expect(transcriptExistsIn(missing, openTestUUID)).To(gomega.BeTrue(),
			"a lookup that cannot be performed must keep the resume")
	})

	ginkgo.It("reports false only when the root is readable and the file is absent", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(transcriptExistsIn(dir, openTestUUID)).To(gomega.BeFalse())
	})
})

// probingDeadResumeTabClient is deadResumeTabClient with a process probe: the
// screen shows the dead-resume notices while the probe reports whether a
// process is still attached to the pane's tty.
type probingDeadResumeTabClient struct {
	deadResumeTabClient
	alive bool
}

func (f *probingDeadResumeTabClient) PaneHasProcess(context.Context, string) (bool, error) {
	return f.alive, nil
}

var _ = ginkgo.Describe("a dead-pane screen verdict is confirmed by the pane's process state", func() {
	ginkgo.It("does not declare a live pane dead when its scrollback shows a line-initial marker", func() {
		tabs := &probingDeadResumeTabClient{alive: true}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(30*time.Second),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(AsComposerBusy(err)).To(gomega.BeTrue(),
			"a live pane with a quoted marker must time out as composer-busy, never be declared dead")
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
	})

	ginkgo.It("declares the pane dead when the probe reports no process", func() {
		tabs := &probingDeadResumeTabClient{alive: false}
		err := SendWhenReadyWithin(
			context.Background(), tabs, "pane-1", "hello", steppingClockEvery(30*time.Second),
			time.Minute,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("ended before its composer appeared"))
		gomega.Expect(tabs.texts).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("tabClient.PaneHasProcess", func() {
	newProbe := func(jsonOut string) paneProcessProbe {
		dir := ginkgo.GinkgoT().TempDir()
		stubPath := filepath.Join(dir, "wezterm")
		script := "#!/bin/sh\ncat <<'JSON'\n" + jsonOut + "\nJSON\n"
		gomega.Expect(os.WriteFile(stubPath, []byte(script), 0o700)).To(gomega.Succeed())
		probe, ok := newTabClientWithSubmitDelay(stubPath, 0).(paneProcessProbe)
		gomega.Expect(ok).To(gomega.BeTrue())
		return probe
	}

	ginkgo.It("reports not alive when the pane is absent from the list", func() {
		probe := newProbe(`[{"pane_id": 7, "tty_name": "/dev/ttys001"}]`)
		alive, err := probe.PaneHasProcess(context.Background(), "42")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(alive).To(gomega.BeFalse())
	})

	ginkgo.It("fails open when the listed pane carries no tty", func() {
		probe := newProbe(`[{"pane_id": 42, "tty_name": ""}]`)
		alive, err := probe.PaneHasProcess(context.Background(), "42")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(alive).To(gomega.BeTrue())
	})

	ginkgo.It("fails open when ps cannot read the tty", func() {
		probe := newProbe(`[{"pane_id": 42, "tty_name": "/dev/ttys999999"}]`)
		alive, err := probe.PaneHasProcess(context.Background(), "42")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(alive).To(gomega.BeTrue())
	})
})
