// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("wrapper-owned PTY session exit records", func() {
	var (
		previousTmuxBin string
		fakeTmux        string
	)

	ginkgo.BeforeEach(func() {
		previousTmuxBin = tmuxBin
		dir := ginkgo.GinkgoT().TempDir()
		fakeTmux = filepath.Join(dir, "tmux")
		// The server exits 0 when its session file disappears, so a natural exit
		// (the interactive claude leaving) reaps a clean exit code, while Stop's
		// SIGKILL leaves a signalled wait status.
		script := `#!/bin/sh
sock=""
prev=""
for a in "$@"; do
  if [ "$prev" = "-S" ]; then sock="$a"; fi
  prev="$a"
done
cmd=""
for a in "$@"; do
  case "$a" in
    -D) cmd="server" ;;
    display-message) cmd="pid" ;;
    new-session) cmd="new" ;;
    has-session) cmd="has" ;;
    kill-server) cmd="kill" ;;
  esac
done
case "$cmd" in
  server)
    echo $$ > "$sock.pid"
    : > "$sock"
    while [ ! -f "$sock.session" ]; do sleep 0.05; done
    while [ -f "$sock.session" ]; do sleep 0.05; done
    exit 0
    ;;
  pid)
    [ -f "$sock.pid" ] && cat "$sock.pid"
    ;;
  new)
    printf '%s\n' "$*" > "$sock.session"
    ;;
  has)
    p="$(cat "$sock.pid" 2>/dev/null)" || exit 1
    [ -n "$p" ] || exit 1
    case "$(ps -o stat= -p "$p" 2>/dev/null)" in Z*|"") exit 1 ;; esac
    [ -f "$sock.session" ]
    ;;
  kill)
    rm -f "$sock.session"
    ;;
esac
`
		gomega.Expect(os.WriteFile(fakeTmux, []byte(script), 0o755)).To(gomega.Succeed())
		tmuxBin = fakeTmux
	})

	ginkgo.AfterEach(func() {
		tmuxBin = previousTmuxBin
	})

	newRecorderSupervisor := func() (*supervisor, *SessionExitFileRecorder) {
		store := NewSessionStore(ginkgo.GinkgoT().TempDir())
		s, ok := NewSupervisor(
			"claude",
			libtime.NewCurrentDateTime(),
			"http://localhost:0",
			store,
		).(*supervisor)
		gomega.Expect(ok).To(gomega.BeTrue())
		recorder := &SessionExitFileRecorder{
			Dir:  ginkgo.GinkgoT().TempDir(),
			Logf: func(string) {},
		}
		s.SetSessionExitRecorder(recorder)
		return s, recorder
	}

	recordLine := func(recorder *SessionExitFileRecorder, sid string) string {
		path := filepath.Join(recorder.Dir, "session-"+sid+".log")
		gomega.Eventually(func() string {
			data, err := os.ReadFile(path)
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(data))
		}, 5*time.Second, 50*time.Millisecond).ShouldNot(gomega.BeEmpty())
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return strings.TrimSpace(string(data))
	}

	ginkgo.It("records a tab session exit with kind, signal, sender and writer=wrapper when Stop ends it", func() {
		s, recorder := newRecorderSupervisor()
		session, err := s.Spawn(context.Background(), SpawnOptions{
			Cwd:         ginkgo.GinkgoT().TempDir(),
			Multiplexer: MultiplexerTmux,
			Label:       "pty-exit-record",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Multiplexer).NotTo(gomega.BeNil())

		gomega.Expect(s.Stop(context.Background(), session.ID)).To(gomega.Succeed())

		line := recordLine(recorder, session.ID)
		gomega.Expect(line).To(gomega.ContainSubstring("kind=signalled"))
		gomega.Expect(line).To(gomega.ContainSubstring("session=" + session.ID))
		gomega.Expect(line).To(gomega.ContainSubstring("signal=SIGKILL"))
		gomega.Expect(line).To(gomega.ContainSubstring("sender=stop-api"))
		gomega.Expect(line).To(gomega.ContainSubstring("writer=wrapper"))
	})

	ginkgo.It("records a tab session exit when the session ends on its own", func() {
		s, recorder := newRecorderSupervisor()
		session, err := s.Spawn(context.Background(), SpawnOptions{
			Cwd:         ginkgo.GinkgoT().TempDir(),
			Multiplexer: MultiplexerTmux,
			Label:       "pty-natural-exit",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Multiplexer).NotTo(gomega.BeNil())

		// The interactive child leaving closes the tmux session; the watcher sees
		// has-session fail and settles the child. Wait past the fake server's poll
		// so it observes the session file before it is removed.
		time.Sleep(200 * time.Millisecond)
		gomega.Expect(os.Remove(session.Multiplexer.Socket + ".session")).To(gomega.Succeed())

		line := recordLine(recorder, session.ID)
		gomega.Expect(line).To(gomega.ContainSubstring("kind=exited"))
		gomega.Expect(line).To(gomega.ContainSubstring("session=" + session.ID))
		gomega.Expect(line).To(gomega.ContainSubstring("signal=none"))
		gomega.Expect(line).To(gomega.ContainSubstring("sender=none"))
		gomega.Expect(line).To(gomega.ContainSubstring("writer=wrapper"))
	})

	ginkgo.It("records a wrapper-owned PTY session's exit after a daemon restart adopts it", func() {
		store := NewSessionStore(ginkgo.GinkgoT().TempDir())
		first, ok := NewSupervisor(
			"claude",
			libtime.NewCurrentDateTime(),
			"http://localhost:0",
			store,
		).(*supervisor)
		gomega.Expect(ok).To(gomega.BeTrue())
		recorder := &SessionExitFileRecorder{
			Dir:  ginkgo.GinkgoT().TempDir(),
			Logf: func(string) {},
		}
		first.SetSessionExitRecorder(recorder)
		session, err := first.Spawn(context.Background(), SpawnOptions{
			Cwd:         ginkgo.GinkgoT().TempDir(),
			Multiplexer: MultiplexerTmux,
			Label:       "pty-adopted-exit",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Multiplexer).NotTo(gomega.BeNil())

		successor, ok := NewSupervisor(
			"claude",
			libtime.NewCurrentDateTime(),
			"http://localhost:0",
			store,
		).(*supervisor)
		gomega.Expect(ok).To(gomega.BeTrue())
		successor.SetSessionExitRecorder(recorder)
		report, err := successor.Adopt(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Adopted).To(gomega.ContainElement(session.ID))

		time.Sleep(200 * time.Millisecond)
		gomega.Expect(os.Remove(session.Multiplexer.Socket + ".session")).To(gomega.Succeed())

		line := recordLine(recorder, session.ID)
		gomega.Expect(line).To(gomega.ContainSubstring("session=" + session.ID))
		gomega.Expect(line).To(gomega.ContainSubstring("writer=wrapper"))
	})

	ginkgo.It("records no exit record for a session that is still running", func() {
		s, recorder := newRecorderSupervisor()
		session, err := s.Spawn(context.Background(), SpawnOptions{
			Cwd:         ginkgo.GinkgoT().TempDir(),
			Multiplexer: MultiplexerTmux,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		path := filepath.Join(recorder.Dir, "session-"+session.ID+".log")
		_, statErr := os.Stat(path)
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
		gomega.Expect(s.Stop(context.Background(), session.ID)).To(gomega.Succeed())
	})
})
