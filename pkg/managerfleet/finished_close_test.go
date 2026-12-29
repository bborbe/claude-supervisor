// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

const (
	finishedSID = "99999999-0000-0000-0000-00000000000f"
	surfaceTab  = "cli"
	surfaceBg   = "sdk-cli"
)

type noChildren struct{}

func (noChildren) List(context.Context) ([]pkg.Session, error) { return nil, nil }

// guardedCloserFake records the closes it was asked for.
type guardedCloserFake struct {
	calls  []string
	result string
}

func (c *guardedCloserFake) CloseGuarded(_ context.Context, kind, sessionID string) (string, string) {
	c.calls = append(c.calls, kind+":"+sessionID)
	return c.result, ""
}

// finishedFixture is one session on disk — registry entry and transcript — with its
// pages served by a fake vault-api, driven by a clock the spec moves.
type finishedFixture struct {
	root       string
	cwd        string
	entrypoint string
	status     string
	pid        int
	start      time.Time
	clock      libtime.CurrentDateTime
	vault      fakeVault
	closer     *guardedCloserFake
	pane       *fakePane
	job        *managerfleet.FinishedCloser
	lines      []string
}

func newFinishedFixture(kind, entrypoint string) *finishedFixture {
	f := &finishedFixture{
		root:       ginkgo.GinkgoT().TempDir(),
		cwd:        ginkgo.GinkgoT().TempDir(),
		entrypoint: entrypoint,
		status:     "idle",
		pid:        os.Getpid(),
		start:      time.Now().Truncate(time.Second),
		clock:      libtime.NewCurrentDateTime(),
		vault: fakeVault{rows: map[string][]pkg.VaultAPIRow{
			kind: {{ID: "p1", Title: "Page", Vault: "v", SessionID: finishedSID, Status: "completed"}},
		}},
		closer: &guardedCloserFake{result: managerfleet.StopClosed},
		pane:   &fakePane{pane: "7"},
	}
	f.at(0)
	f.register()
	f.transcript(0, assistantLine(f.start, "👤 You: nothing"))
	registry := pkg.NewSessionRegistry(filepath.Join(f.root, "registry"))
	f.job = &managerfleet.FinishedCloser{
		Rows: pkg.VaultAPIFlaggedRowsSource{
			Client: f.vault, Supervisor: noChildren{}, Registry: registry, Now: f.clock,
		},
		Registry: registry,
		Closer:   f.closer,
		Pane:     f.pane,
		Now:      f.clock,
		Logf:     func(line string) { f.lines = append(f.lines, line) },
		Deps: managerfleet.CloseDeps{
			RegistryDir: filepath.Join(f.root, "registry"),
			ProjectsDir: filepath.Join(f.root, "projects"),
			HoldStore:   filepath.Join(f.root, "holds.json"),
			Store:       emptyStore,
			Lister:      fixtureLister{known: true},
			NewAnchor:   func() managerfleet.AnchorReader { return &managerfleet.VaultAnchor{Client: f.vault} },
			Anchor:      &managerfleet.VaultAnchor{Client: f.vault},
			Pane:        f.pane,
		},
	}
	return f
}

// at moves the clock to minute m after the session went idle.
func (f *finishedFixture) at(m int) { f.clock.SetNow(libtime.DateTime(f.minute(m))) }

func (f *finishedFixture) minute(m int) time.Time { return f.start.Add(time.Duration(m) * time.Minute) }

func (f *finishedFixture) tickAt(m int) {
	f.at(m)
	f.job.Tick(context.Background())
}

func (f *finishedFixture) registryFile() string { return filepath.Join(f.root, "registry", "a.json") }

func (f *finishedFixture) register() {
	raw, err := json.Marshal(map[string]any{
		"sessionId": finishedSID, "pid": f.pid, "kind": "interactive",
		"entrypoint": f.entrypoint, "status": f.status, "name": "w1", "cwd": f.cwd,
	})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.MkdirAll(filepath.Dir(f.registryFile()), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(f.registryFile(), raw, 0o600)).To(gomega.Succeed())
}

// transcript writes the session's transcript as last touched at minute m.
func (f *finishedFixture) transcript(m int, lines ...string) {
	path := filepath.Join(f.root, "projects", "p", finishedSID+".jsonl")
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, f.minute(m), f.minute(m))).To(gomega.Succeed())
}

// staleTranscript gives the session a second, older transcript, as a resume from
// another directory leaves behind. Its directory sorts before the live one.
func (f *finishedFixture) staleTranscript() {
	path := filepath.Join(f.root, "projects", "a", finishedSID+".jsonl")
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	line := assistantLine(f.minute(-60), "👤 You: nothing") + "\n"
	gomega.Expect(os.WriteFile(path, []byte(line), 0o600)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, f.minute(-60), f.minute(-60))).To(gomega.Succeed())
}

func (f *finishedFixture) log() string { return strings.Join(f.lines, "\n") }

// expectKept asserts the session stayed open, unasked, with the reason in the log.
func (f *finishedFixture) expectKept(token string) {
	gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
	gomega.Expect(f.pane.sent).To(gomega.BeEmpty())
	gomega.Expect(f.log()).To(gomega.ContainSubstring("result=refused:" + token))
}

func transcriptLine(kind string, at time.Time, text string) string {
	return fmt.Sprintf(`{"type":%q,"timestamp":%q,"message":{"role":%q,"content":[{"type":"text","text":%q}]}}`,
		kind, at.UTC().Format(time.RFC3339Nano), kind, text)
}

func assistantLine(at time.Time, text string) string { return transcriptLine("assistant", at, text) }

var _ = ginkgo.Describe("FinishedCloser", func() {
	// The rule is one rule: each of the six rows fails when its kind or its surface
	// is dropped.
	ginkgo.DescribeTable("closes an idle finished session within 30 minutes",
		func(kind, entrypoint string) {
			f := newFinishedFixture(kind, entrypoint)
			for minute := 0; minute <= 25; minute += 5 {
				f.tickAt(minute)
			}
			gomega.Expect(f.closer.calls).NotTo(gomega.BeEmpty(), f.log())
			gomega.Expect(f.closer.calls[0]).To(gomega.Equal(kind + ":" + finishedSID))
			gomega.Expect(f.log()).To(gomega.ContainSubstring("step=closed result=closed"))
		},
		ginkgo.Entry("task, headless", "task", surfaceBg),
		ginkgo.Entry("task, tab", "task", surfaceTab),
		ginkgo.Entry("goal, headless", "goal", surfaceBg),
		ginkgo.Entry("goal, tab", "goal", surfaceTab),
		ginkgo.Entry("topic, headless", "topic", surfaceBg),
		ginkgo.Entry("topic, tab", "topic", surfaceTab),
	)

	ginkgo.It("treats an aborted page like a completed one", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.vault.rows["goal"][0].Status = "aborted"
		f.tickAt(15)
		gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
	})

	ginkgo.It("names why a headless session was closed without being asked", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.tickAt(15)
		gomega.Expect(f.log()).To(gomega.ContainSubstring("not asked: a headless session"))
	})

	ginkgo.It("keeps the idle reaper off a finished session it still handles, not off one with work", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.tickAt(14)
		gomega.Expect(f.job.KeepReason(finishedSID)).NotTo(gomega.BeEmpty())
		f.vault.rows["task"] = []pkg.VaultAPIRow{
			{ID: "t2", Title: "Still open", Vault: "v", SessionID: finishedSID, Status: "in_progress"},
		}
		f.tickAt(14)
		gomega.Expect(f.job.KeepReason(finishedSID)).To(gomega.BeEmpty())
	})

	ginkgo.It("leaves a session alone below the idle floor", func() {
		f := newFinishedFixture("goal", surfaceTab)
		f.tickAt(14)
		gomega.Expect(f.pane.sent).To(gomega.BeEmpty())
		gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.Describe("the order of the two steps", func() {
		ginkgo.It("asks a tab first and closes it only when the ask did not end it", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			gomega.Expect(f.pane.sent).To(gomega.Equal([]string{managerfleet.SessionCloseCommand}))
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
			gomega.Expect(f.log()).To(gomega.ContainSubstring("step=asked result=sent"))

			f.tickAt(20)
			gomega.Expect(f.pane.sent).To(gomega.HaveLen(1), "one ask per session")
			gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
			gomega.Expect(f.log()).To(gomega.ContainSubstring("step=closed result=closed"))
		})

		ginkgo.It("names the ask as the step when the session closed itself", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			gomega.Expect(os.Remove(f.registryFile())).To(gomega.Succeed())
			f.tickAt(20)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
			gomega.Expect(f.log()).To(gomega.ContainSubstring("step=asked result=closed"))
		})

		ginkgo.It("does not ask a tab that already ran its close", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.transcript(0, assistantLine(f.start, "👤 You: nothing — session closed"))
			f.tickAt(15)
			gomega.Expect(f.pane.sent).To(gomega.BeEmpty())
			gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
		})

		ginkgo.It("closes a tab no terminal shows without the ask", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.pane.pane = ""
			f.tickAt(15)
			gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
			gomega.Expect(f.log()).To(gomega.ContainSubstring("no terminal shows the session"))
		})

		ginkgo.It("waits while the asked session is still finishing its close", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			f.transcript(19, assistantLine(f.minute(19), "👤 You: nothing"))
			f.tickAt(20)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
			f.tickAt(25)
			gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
		})

		ginkgo.It("starts the floor over when somebody prompts the session after the ask", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			f.transcript(17,
				transcriptLine("user", f.minute(16), "one more question"),
				assistantLine(f.minute(17), "👤 You: nothing"))
			f.tickAt(20)
			f.tickAt(25)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
			f.tickAt(32)
			gomega.Expect(f.pane.sent).To(gomega.HaveLen(2))
		})

		ginkgo.It("sees the prompt of a resumed session that left an older transcript behind", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.staleTranscript()
			f.tickAt(15)
			f.transcript(17,
				transcriptLine("user", f.minute(16), "one more question"),
				assistantLine(f.minute(17), "👤 You: nothing"))
			f.tickAt(20)
			f.tickAt(25)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
		})

		ginkgo.It("takes a question about the close command for a prompt", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			f.transcript(17,
				transcriptLine("user", f.minute(16), "why did you run /vault-cli:session-close?"),
				assistantLine(f.minute(17), "👤 You: nothing"))
			f.tickAt(20)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
		})

		ginkgo.It("does not take the ask itself or a tool result for a prompt", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.tickAt(15)
			f.transcript(17,
				transcriptLine("user", f.minute(16), "<command-name>/vault-cli:session-close</command-name>"),
				transcriptLine("user", f.minute(16), "<command-message>vault-cli:session-close</command-message>\n"+
					"<command-name>/vault-cli:session-close</command-name>"),
				transcriptLine("user", f.minute(16), managerfleet.SessionCloseCommand),
				fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
					f.minute(16).UTC().Format(time.RFC3339Nano)),
				assistantLine(f.minute(17), "👤 You: nothing"))
			f.tickAt(20)
			gomega.Expect(f.closer.calls).To(gomega.HaveLen(1))
		})

		ginkgo.It("does not close a tab it failed to ask, and asks again", func() {
			f := newFinishedFixture("topic", surfaceTab)
			f.pane.sendErr = stderrors.New("composer holds a draft")
			f.tickAt(15)
			f.tickAt(20)
			gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
			gomega.Expect(f.log()).To(gomega.ContainSubstring("result=refused:" + managerfleet.TokenAskFailed))
			f.pane.sendErr = nil
			f.tickAt(25)
			gomega.Expect(f.pane.sent).To(gomega.ContainElement(managerfleet.SessionCloseCommand))
		})
	})

	for _, surface := range []string{surfaceTab, surfaceBg} {
		ginkgo.Describe("keeps open, on "+surface, func() {
			var f *finishedFixture
			ginkgo.BeforeEach(func() { f = newFinishedFixture("goal", surface) })

			ginkgo.It("a busy session", func() {
				f.status = "busy"
				f.register()
				f.tickAt(60)
				f.expectKept(managerfleet.TokenBusyTarget)
			})

			ginkgo.It("a session on operator hold", func() {
				gomega.Expect(os.WriteFile(filepath.Join(f.root, "holds.json"),
					[]byte(`{"holds":{"`+finishedSID+`":{"reason":"mine"}}}`), 0o600)).To(gomega.Succeed())
				f.tickAt(60)
				f.expectKept(managerfleet.TokenHeldSession)
				gomega.Expect(f.job.KeepReason(finishedSID)).To(gomega.Equal(managerfleet.TokenHeldSession))
			})

			ginkgo.It("a session waiting for an answer", func() {
				f.transcript(0, assistantLine(f.start, "👤 You: pick — 1. A · 2. B"))
				f.tickAt(60)
				gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
				gomega.Expect(f.pane.sent).To(gomega.BeEmpty())
				gomega.Expect(f.log()).To(gomega.MatchRegexp(
					"result=refused:(awaiting-answer|gate-held|gate-unanswerable)"))
			})

			ginkgo.It("a resumed session waiting for an answer", func() {
				f.staleTranscript()
				f.transcript(0, assistantLine(f.start, "👤 You: pick — 1. A · 2. B"))
				f.tickAt(60)
				gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
				gomega.Expect(f.pane.sent).To(gomega.BeEmpty())
				gomega.Expect(f.log()).To(gomega.MatchRegexp(
					"result=refused:(awaiting-answer|gate-held|gate-unanswerable)"))
			})

			ginkgo.It("the only session in a dirty worktree", func() {
				dirtyWorktree(f.cwd)
				f.tickAt(60)
				f.expectKept(managerfleet.TokenDirtyWorktree)
				gomega.Expect(f.job.KeepReason(finishedSID)).To(gomega.Equal(managerfleet.TokenDirtyWorktree))
			})

			ginkgo.It("a session that also holds an unfinished page", func() {
				f.vault.rows["task"] = []pkg.VaultAPIRow{
					{ID: "t2", Title: "Still open", Vault: "v", SessionID: finishedSID, Status: "in_progress"},
				}
				f.tickAt(60)
				f.expectKept(managerfleet.TokenUnfinishedPage)
				gomega.Expect(f.log()).To(gomega.ContainSubstring("Still open"))
			})
		})
	}

	ginkgo.It("logs a refusal once, not on every tick", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.status = "busy"
		f.register()
		f.tickAt(20)
		f.tickAt(25)
		gomega.Expect(f.lines).To(gomega.HaveLen(1))
	})

	ginkgo.It("leaves a vault another daemon serves alone", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.job.Serves = func(context.Context, string) bool { return false }
		f.tickAt(60)
		gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("closes nothing when the page index cannot be read", func() {
		f := newFinishedFixture("goal", surfaceBg)
		f.vault.err = stderrors.New("vault-api down")
		f.job.Rows = pkg.VaultAPIFlaggedRowsSource{
			Client: f.vault, Supervisor: noChildren{}, Registry: f.job.Registry, Now: f.clock,
		}
		f.tickAt(60)
		gomega.Expect(f.closer.calls).To(gomega.BeEmpty())
		gomega.Expect(f.log()).To(gomega.ContainSubstring("action=failed"))
	})

	ginkgo.It("refuses the terminal-task reaper a tab, which must be asked first", func() {
		f := newFinishedFixture("task", surfaceTab)
		gomega.Expect(f.job.RefuseTerminal(context.Background(), finishedSID)).
			To(gomega.Equal(managerfleet.TokenTabAskedFirst))
	})

	ginkgo.It("refuses the terminal-task reaper a session in the middle of a turn", func() {
		f := newFinishedFixture("task", surfaceBg)
		gomega.Expect(f.job.RefuseTerminal(context.Background(), finishedSID)).To(gomega.BeEmpty())
		f.status = "busy"
		f.register()
		gomega.Expect(f.job.RefuseTerminal(context.Background(), finishedSID)).
			To(gomega.Equal(managerfleet.TokenBusyTarget))
	})
})

var _ = ginkgo.Describe("the closer of a long-running daemon", func() {
	// The anchor reads the index once. Before NewAnchor the daemon kept the first
	// read for its whole life, so a page completed later was refused forever.
	ginkgo.It("judges a page by its status at this close, not at the first one", func() {
		fixture := newNonTerminalFixture("in_progress", nil)
		status := "in_progress"
		fixture.deps.NewAnchor = func() managerfleet.AnchorReader {
			return &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: fixture.sessionID, Status: status}},
			}}}
		}
		closer := managerfleet.NewInProcessCloser(fixture.deps)

		refusal, _, err := closer.Close(context.Background(), fixture.sessionID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(refusal).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))

		status = "completed"
		refusal, detail, err := closer.Close(context.Background(), fixture.sessionID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(refusal).To(gomega.BeEmpty(), detail)
		fixture.stopOnSuccess()
	})
})

// dirtyWorktree turns dir into a git repo with one tracked, modified file.
func dirtyWorktree(dir string) {
	file := filepath.Join(dir, "f")
	gomega.Expect(os.WriteFile(file, []byte("a"), 0o600)).To(gomega.Succeed())
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "f"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "x"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	}
	gomega.Expect(os.WriteFile(file, []byte("b"), 0o600)).To(gomega.Succeed())
}
