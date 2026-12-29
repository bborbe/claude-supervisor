// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// terminalLog records which terminal was read and typed into.
type terminalLog struct {
	calls    []string
	panes    []PaneRecord
	panesErr error
}

func (l *terminalLog) List(context.Context) ([]PaneRecord, error) { return l.panes, l.panesErr }

func (l *terminalLog) ReadText(_ context.Context, paneID int, escapes bool, scrollback int) (string, error) {
	l.calls = append(l.calls, fmt.Sprintf("read pane %d escapes=%t scrollback=%d", paneID, escapes, scrollback))
	return "", nil
}

func (l *terminalLog) TypeText(_ context.Context, paneID int, text string) error {
	l.calls = append(l.calls, fmt.Sprintf("type pane %d %q", paneID, text))
	return nil
}

type socketLog struct{ log *terminalLog }

func (s socketLog) Screen(_ context.Context, socket string, tty string) (string, error) {
	s.log.calls = append(s.log.calls, "read socket "+socket+" "+tty)
	return "", nil
}

func (s socketLog) Type(_ context.Context, socket string, text string) error {
	s.log.calls = append(s.log.calls, fmt.Sprintf("type socket %s %q", socket, text))
	return nil
}

var _ = ginkgo.Describe("TabTerminals", func() {
	var (
		ctx      context.Context
		log      *terminalLog
		registry *fakeTabTerminalRegistry
		snapshot DtachSnapshot
		snapErr  error
		projects string
	)

	const server = "dtach -A /tmp/s.sock -r winch claude"

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		log = &terminalLog{}
		registry = &fakeTabTerminalRegistry{entries: []RegistryEntry{
			{PID: 100, SessionID: tabSessionID, Entrypoint: "cli"},
		}}
		snapshot, snapErr = nil, nil
		projects = ginkgo.GinkgoT().TempDir()
	})

	use := func() error {
		terminals := NewTabTerminals(registry, log, socketLog{log: log},
			func(context.Context) (DtachSnapshot, error) { return snapshot, snapErr }, NewTabTranscripts(projects))
		terminal, err := terminals.Resolve(ctx, tabSessionID)
		if err != nil {
			return err
		}
		if _, err := terminal.Screen(ctx); err != nil {
			return err
		}
		return terminal.Type(ctx, "hi")
	}

	ginkgo.It("uses the pane of a session without dtach", func() {
		snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "claude"}}
		log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}, {PaneID: 8, TTYName: "/dev/ttys002"}}
		gomega.Expect(use()).To(gomega.Succeed())
		gomega.Expect(log.calls).To(gomega.Equal([]string{
			"read pane 7 escapes=true scrollback=0", `type pane 7 "hi"`,
		}))
	})

	ginkgo.It("reads the pane that shows a dtach session and types through the socket", func() {
		snapshot = DtachSnapshot{
			{PID: 90, PPID: 1, TTY: "??", Args: server},
			{PID: 100, PPID: 90, TTY: "ttys009", Args: "claude"},
			{PID: 91, PPID: 50, TTY: "ttys001", Args: server},
		}
		log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}}
		gomega.Expect(use()).To(gomega.Succeed())
		gomega.Expect(log.calls).To(gomega.Equal([]string{
			"read pane 7 escapes=true scrollback=0", `type socket /tmp/s.sock "hi"`,
		}))
	})

	ginkgo.DescribeTable("captures the screen of a dtach session no WezTerm pane shows",
		func(panesErr error) {
			snapshot = DtachSnapshot{
				{PID: 90, PPID: 1, TTY: "??", Args: server},
				{PID: 100, PPID: 90, TTY: "ttys009", Args: "claude"},
			}
			log.panesErr = panesErr
			gomega.Expect(use()).To(gomega.Succeed())
			gomega.Expect(log.calls).To(gomega.Equal([]string{
				"read socket /tmp/s.sock ttys009", `type socket /tmp/s.sock "hi"`,
			}))
		},
		ginkgo.Entry("detached", nil),
		ginkgo.Entry("WezTerm is not running", stderrors.New("no mux")),
	)

	ginkgo.It("waits when panes cannot be listed and somebody looks at the dtach session", func() {
		snapshot = DtachSnapshot{
			{PID: 90, PPID: 1, TTY: "??", Args: server},
			{PID: 100, PPID: 90, TTY: "ttys009", Args: "claude"},
			{PID: 91, PPID: 50, TTY: "ttys001", Args: server},
		}
		log.panesErr = stderrors.New("no mux")
		gomega.Expect(use()).NotTo(gomega.Succeed())
		gomega.Expect(log.calls).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("finds no terminal rather than a wrong one",
		func(arrange func()) {
			arrange()
			gomega.Expect(use()).NotTo(gomega.Succeed())
			gomega.Expect(log.calls).To(gomega.BeEmpty())
		},
		ginkgo.Entry("the process is gone", func() {}),
		ginkgo.Entry("the pid belongs to another program now", func() {
			snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "vim"}}
			log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}}
		}),
		ginkgo.Entry("no pane has its terminal", func() {
			snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "claude"}}
		}),
		ginkgo.Entry("two panes claim its terminal", func() {
			snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "claude"}}
			log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}, {PaneID: 8, TTYName: "/dev/ttys001"}}
		}),
		ginkgo.Entry("the pane list cannot be read", func() {
			snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "claude"}}
			log.panesErr = stderrors.New("no mux")
		}),
		ginkgo.Entry("the process table cannot be read", func() { snapErr = stderrors.New("ps failed") }),
		ginkgo.Entry("the registry cannot be read", func() { registry.err = stderrors.New("unreadable") }),
		ginkgo.Entry("its terminal shows a background job instead", func() {
			registry.entries[0].ParkedJobID = "job"
			snapshot = DtachSnapshot{{PID: 100, PPID: 50, TTY: "ttys001", Args: "claude"}}
			log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}}
		}),
	)

	ginkgo.Context("a background session", func() {
		const front = otherTabSessionID
		continued := func(id string) string {
			return `{"type":"continued-in","sessionId":"` + front + `","continuedInSessionId":"` + id + `"}`
		}
		end := func(entries ...string) {
			appendEntries(filepath.Join(projects, "-work", front+".jsonl"), entries...)
		}

		ginkgo.BeforeEach(func() {
			registry.entries = []RegistryEntry{
				{PID: 100, SessionID: tabSessionID, Entrypoint: "cli", Kind: "bg", JobID: "job"},
				{PID: 200, SessionID: front, Entrypoint: "cli", Kind: "interactive", ParkedJobID: "job"},
			}
			snapshot = DtachSnapshot{
				{PID: 100, PPID: 50, TTY: "ttys017", Args: "claude bg-spare"},
				{PID: 190, PPID: 1, TTY: "??", Args: server},
				{PID: 200, PPID: 190, TTY: "ttys009", Args: "claude"},
				{PID: 191, PPID: 50, TTY: "ttys001", Args: server},
			}
			log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys001"}}
		})

		ginkgo.It("is reached through the terminal of the session that shows it", func() {
			// The start of the transcript lies outside the part that is read.
			end(userEntry(strings.Repeat("x", tabTranscriptTail)), continued(tabSessionID), `{"type":"cost-state"}`)
			gomega.Expect(use()).To(gomega.Succeed())
			gomega.Expect(log.calls).To(gomega.Equal([]string{
				"read pane 7 escapes=true scrollback=0", `type socket /tmp/s.sock "hi"`,
			}))
		})

		ginkgo.DescribeTable("gets no key when that session is not certain",
			func(arrange func()) {
				arrange()
				gomega.Expect(use()).NotTo(gomega.Succeed())
				gomega.Expect(log.calls).To(gomega.BeEmpty())
			},
			ginkgo.Entry("nobody shows it", func() {
				end(continued(tabSessionID))
				registry.entries = registry.entries[:1]
			}),
			ginkgo.Entry("its own terminal is a pane", func() {
				registry.entries = registry.entries[:1]
				log.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys017"}}
			}),
			ginkgo.Entry("the process is gone", func() {
				end(continued(tabSessionID))
				snapshot = snapshot[:1]
			}),
			ginkgo.Entry("two sessions show it", func() {
				end(continued(tabSessionID))
				registry.entries = append(registry.entries,
					RegistryEntry{PID: 300, SessionID: "33333333-2222-4333-8444-555555555555", ParkedJobID: "job"})
				snapshot = append(snapshot, DtachProc{PID: 300, PPID: 50, TTY: "ttys002", Args: "claude"})
			}),
			ginkgo.Entry("it never continued", func() { end(userEntry("hello")) }),
			ginkgo.Entry("it continues as another session", func() { end(continued("other")) }),
			ginkgo.Entry("it was used again since", func() { end(continued(tabSessionID), userEntry("hello")) }),
			ginkgo.Entry("it has no transcript", func() {}),
		)
	})
})

type fakeTabTerminalRegistry struct {
	SessionRegistry
	entries []RegistryEntry
	err     error
}

func (f *fakeTabTerminalRegistry) Entries(context.Context) ([]RegistryEntry, error) {
	return f.entries, f.err
}

func sizeIsBack() bool { return true }

func acceptAnyScreen(string) bool { return true }

var _ = ginkgo.Describe("captureScreen", func() {
	ginkgo.It("makes a program redraw that drew nothing useful, and restores its size", func() {
		// Draws only when its terminal shrinks, like Claude Code 2.1.358.
		sizes := filepath.Join(ginkgo.GinkgoT().TempDir(), "sizes")
		cmd := exec.Command("/bin/sh", "-c", `
last=33
trap 'set -- $(stty size); echo $1 >> "$0"; [ $1 -lt $last ] && printf "redrawn"; last=$1' WINCH
printf 'cleared'
while :; do sleep 0.02; done`, sizes)
		screen, err := captureScreen(context.Background(), cmd, 33, 111, 5*time.Second, 200*time.Millisecond,
			func(screen string) bool { return strings.Contains(screen, "redrawn") },
			func() bool {
				seen, err := os.ReadFile(sizes)
				return err == nil && strings.HasSuffix(string(seen), "33\n")
			})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(screen).To(gomega.Equal("redrawn"))
		seen, err := os.ReadFile(sizes)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Fields(string(seen))).To(gomega.Equal([]string{"32", "33"}))
	})

	ginkgo.It("waits for a slow client to pass the restored size on", func() {
		asked := 0
		cmd := exec.Command("/bin/sh", "-c", "printf 'cleared'; sleep 30")
		_, err := captureScreen(context.Background(), cmd, 33, 111, 300*time.Millisecond, 50*time.Millisecond,
			func(string) bool { return false },
			func() bool {
				asked++
				return asked == 3
			})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(asked).To(gomega.Equal(3))
	})

	ginkgo.It("returns what a program draws on a terminal of the given size", func() {
		cmd := exec.Command("/bin/sh", "-c", "stty size; printf 'done'; sleep 30")
		screen, err := captureScreen(context.Background(), cmd, 33, 111, 5*time.Second, 200*time.Millisecond, acceptAnyScreen, sizeIsBack)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(screen).To(gomega.ContainSubstring("33 111"))
		gomega.Expect(screen).To(gomega.HaveSuffix("done"))
		gomega.Expect(cmd.ProcessState).NotTo(gomega.BeNil(), "the program must not outlive the capture")
	})

	ginkgo.It("tells a terminal without a size from one that cannot be asked", func() {
		master, slave, err := openPTY(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer master.Close()
		defer slave.Close()
		rows, cols, ok := terminalSize(slave.Name())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect([]int{rows, cols}).To(gomega.Equal([]int{0, 0}))
		gomega.Expect(setTerminalSize(context.Background(), master, 33, 111)).To(gomega.Succeed())
		rows, cols, ok = terminalSize(slave.Name())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect([]int{rows, cols}).To(gomega.Equal([]int{33, 111}))
		_, _, ok = terminalSize("ttys-none")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("does not wait for quiet once a busy program has drawn enough", func() {
		cmd := exec.Command("/bin/sh", "-c", "while :; do printf 'spin'; sleep 0.02; done")
		started := time.Now()
		_, err := captureScreen(context.Background(), cmd, 24, 80, 10*time.Second, 200*time.Millisecond, acceptAnyScreen, sizeIsBack)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(time.Since(started)).To(gomega.BeNumerically("<", 3*time.Second))
	})

	ginkgo.It("reports a program that draws nothing", func() {
		_, err := captureScreen(context.Background(), exec.Command("/usr/bin/true"), 24, 80,
			300*time.Millisecond, 50*time.Millisecond, acceptAnyScreen, sizeIsBack)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
