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

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("wrapper-owned PTY spawn helpers", func() {
	ginkgo.Describe("validateMultiplexer", func() {
		ginkgo.It("accepts tmux", func() {
			gomega.Expect(validateMultiplexer(context.Background(), MultiplexerTmux)).To(gomega.Succeed())
		})

		ginkgo.It("refuses a multiplexer the wrapper cannot own", func() {
			err := validateMultiplexer(context.Background(), "dtach")
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(errors.Is(err, ErrInvalidSpawnOptions)).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("ptyInnerCommand", func() {
		ginkgo.It("pins the session id and the permission mode on a bare claude", func() {
			inner := ptyInnerCommand("/usr/local/bin/claude", "11111111-2222-3333-4444-555555555555", SpawnOptions{})
			gomega.Expect(inner).To(gomega.Equal(
				`'/usr/local/bin/claude' --session-id '11111111-2222-3333-4444-555555555555' ` +
					`--permission-mode 'auto'`,
			))
		})

		ginkgo.It("passes the resolved model to a bare claude", func() {
			inner := ptyInnerCommand("/usr/local/bin/claude", "11111111-2222-3333-4444-555555555555", SpawnOptions{
				Model: "deepseek-v4-flash-max[1m]",
			})
			gomega.Expect(inner).To(gomega.ContainSubstring(`--model 'deepseek-v4-flash-max[1m]'`))
		})

		ginkgo.It("leaves --permission-mode to the launcher script", func() {
			inner := ptyInnerCommand("/scripts/cc-x", "11111111-2222-3333-4444-555555555555", SpawnOptions{
				Launcher: "/scripts/cc-x",
				Label:    "⚙ t",
			})
			gomega.Expect(inner).To(gomega.Equal(
				`'/scripts/cc-x' --session-id '11111111-2222-3333-4444-555555555555' --name '⚙ t'`,
			))
		})

		ginkgo.It("resumes an existing conversation with --resume instead of --session-id", func() {
			inner := ptyInnerCommand("/usr/local/bin/claude", "11111111-2222-3333-4444-555555555555", SpawnOptions{
				Resume: "11111111-2222-3333-4444-555555555555",
			})
			gomega.Expect(inner).To(gomega.ContainSubstring(`--resume '11111111-2222-3333-4444-555555555555'`))
			gomega.Expect(inner).NotTo(gomega.ContainSubstring("--session-id"))
		})

		ginkgo.It("marks a resume so the launcher skips the operator hand-resume hold", func() {
			inner := ptyInnerCommand("/scripts/cc-x", "11111111-2222-3333-4444-555555555555", SpawnOptions{
				Launcher: "/scripts/cc-x",
				Resume:   "11111111-2222-3333-4444-555555555555",
			})
			gomega.Expect(inner).To(gomega.HavePrefix("export CC_SUPERVISOR_RESUME=1; "))
		})

		ginkgo.It("does not mark a fresh spawn with the resume signal", func() {
			inner := ptyInnerCommand("/scripts/cc-x", "11111111-2222-3333-4444-555555555555", SpawnOptions{
				Launcher: "/scripts/cc-x",
			})
			gomega.Expect(inner).NotTo(gomega.ContainSubstring("CC_SUPERVISOR_RESUME"))
		})
	})

	ginkgo.Describe("ptyEnv", func() {
		ginkgo.It("drops inherited session identity and keeps PATH and launcher overrides", func() {
			env := ptyEnv([]string{
				"PATH=/usr/bin",
				"CLAUDECODE=1",
				"CLAUDE_CODE_ENTRYPOINT=sdk-cli",
				"CLAUDE_CODE_SESSION_ID=abc",
				"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/x",
			}, SpawnOptions{Launcher: "/scripts/cc-x"})
			gomega.Expect(env).To(gomega.ContainElement("PATH=/usr/bin"))
			gomega.Expect(env).To(gomega.ContainElement("CC_PERMISSION_MODE=auto"))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("CLAUDECODE=")))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("CLAUDE_CODE_ENTRYPOINT=")))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("CLAUDE_CODE_SESSION_ID=")))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("CLAUDE_CODE_MESSAGING_SOCKET=")))
		})

		ginkgo.It("drops the daemon's own worker credentials from the tab environment", func() {
			env := ptyEnv([]string{
				"PATH=/usr/bin",
				"GATEWAY_SECRET=invented-gateway-value",
				"ATTENTION_SPAWNER_TOKEN=invented-spawner-value",
			}, SpawnOptions{Launcher: "/scripts/cc-x"})
			gomega.Expect(env).To(gomega.ContainElement("PATH=/usr/bin"))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("GATEWAY_SECRET=")))
			gomega.Expect(env).NotTo(gomega.ContainElement(gomega.HavePrefix("ATTENTION_SPAWNER_TOKEN=")))
		})
	})

	ginkgo.Describe("validatePTYOptions", func() {
		ginkgo.It("refuses policy and permission_prompt", func() {
			gomega.Expect(errors.Is(
				validatePTYOptions(context.Background(), SpawnOptions{Policy: "/p"}),
				ErrInvalidSpawnOptions,
			)).To(gomega.BeTrue())
			gomega.Expect(errors.Is(
				validatePTYOptions(context.Background(), SpawnOptions{PermissionPrompt: "host"}),
				ErrInvalidSpawnOptions,
			)).To(gomega.BeTrue())
			gomega.Expect(validatePTYOptions(context.Background(), SpawnOptions{})).To(gomega.Succeed())
		})
	})

	ginkgo.Describe("waitForTmuxServer", func() {
		ginkgo.It("fails when the server process is already gone instead of auto-starting one", func() {
			err := waitForTmuxServer(
				context.Background(),
				filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.sock"),
				999999,
				libtime.NewCurrentDateTime(),
			)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("exited before answering"))
		})
	})

	ginkgo.Describe("Spawn with an unsupported multiplexer", func() {
		ginkgo.It("refuses before starting anything", func() {
			s, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				NewSessionStore(ginkgo.GinkgoT().TempDir()),
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			_, err := s.Spawn(context.Background(), SpawnOptions{
				Cwd:         ginkgo.GinkgoT().TempDir(),
				Multiplexer: "dtach",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(errors.Is(err, ErrInvalidSpawnOptions)).To(gomega.BeTrue())
			sessions, listErr := s.List(context.Background())
			gomega.Expect(listErr).NotTo(gomega.HaveOccurred())
			gomega.Expect(sessions).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("PTY lifecycle with a fake tmux", func() {
		var (
			previousTmuxBin string
			fakeTmux        string
		)

		ginkgo.BeforeEach(func() {
			previousTmuxBin = tmuxBin
			dir := ginkgo.GinkgoT().TempDir()
			fakeTmux = filepath.Join(dir, "tmux")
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
    while true; do sleep 0.1; done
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
    if [ -f "$sock.pid" ]; then kill "$(cat "$sock.pid")" 2>/dev/null; fi
    rm -f "$sock.session" "$sock"
    ;;
esac
`
			gomega.Expect(os.WriteFile(fakeTmux, []byte(script), 0o755)).To(gomega.Succeed())
			tmuxBin = fakeTmux
		})

		ginkgo.AfterEach(func() {
			tmuxBin = previousTmuxBin
		})

		newTestSupervisor := func() *supervisor {
			s, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				NewSessionStore(ginkgo.GinkgoT().TempDir()),
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			return s
		}

		ginkgo.It("spawns, records the socket and server pid, and registers the session", func() {
			s := newTestSupervisor()
			session, err := s.Spawn(context.Background(), SpawnOptions{
				Cwd:         ginkgo.GinkgoT().TempDir(),
				Multiplexer: MultiplexerTmux,
				Label:       "pty-test",
				Model:       "test-model",
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(session.Multiplexer).NotTo(gomega.BeNil())
			gomega.Expect(session.Multiplexer.Kind).To(gomega.Equal(MultiplexerTmux))
			gomega.Expect(session.Multiplexer.ServerPID).To(gomega.BeNumerically(">", 0))
			gomega.Expect(session.Multiplexer.Socket).To(gomega.HaveSuffix(ptySocketName))
			gomega.Expect(session.Mode).To(gomega.Equal(SpawnModeInteractive))

			listed, err := s.List(context.Background())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(listed).To(gomega.HaveLen(1))
			gomega.Expect(listed[0].ID).To(gomega.Equal(session.ID))
			_, err = s.Get(context.Background(), session.ID)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			record, err := s.store.Load(context.Background(), session.ID)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(record.Multiplexer).NotTo(gomega.BeNil())
			gomega.Expect(record.Multiplexer.ServerPID).To(gomega.Equal(session.Multiplexer.ServerPID))

			inner, err := os.ReadFile(session.Multiplexer.Socket + ".session")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(inner)).To(gomega.ContainSubstring("--session-id '" + session.ID + "'"))
			gomega.Expect(string(inner)).To(gomega.ContainSubstring("--model 'test-model'"))
			gomega.Expect(string(inner)).To(gomega.ContainSubstring("--name 'pty-test'"))

			gomega.Expect(s.Stop(context.Background(), session.ID)).To(gomega.Succeed())
			gomega.Eventually(func() State {
				got, getErr := s.Get(context.Background(), session.ID)
				if getErr != nil {
					return ""
				}
				return got.State
			}, 8*time.Second, 200*time.Millisecond).Should(gomega.Equal(StateExited))
		})

		ginkgo.It("adopts a surviving PTY record across a restart and prunes one whose socket is gone", func() {
			store := NewSessionStore(ginkgo.GinkgoT().TempDir())
			first, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				store,
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			session, err := first.Spawn(context.Background(), SpawnOptions{
				Cwd:         ginkgo.GinkgoT().TempDir(),
				Multiplexer: MultiplexerTmux,
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			successor, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				store,
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			report, err := successor.Adopt(context.Background())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(report.Adopted).To(gomega.ContainElement(session.ID))
			adopted, err := successor.Get(context.Background(), session.ID)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(adopted.Multiplexer).NotTo(gomega.BeNil())
			gomega.Expect(successor.Stop(context.Background(), session.ID)).To(gomega.Succeed())
			gomega.Eventually(func() bool {
				return !processAlive(session.Multiplexer.ServerPID)
			}, 5*time.Second, 100*time.Millisecond).Should(gomega.BeTrue())

			// A record whose socket vanished is pruned instead of adopted.
			_ = os.Remove(session.Multiplexer.Socket)
			second, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				store,
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			report, err = second.Adopt(context.Background())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(report.Adopted).NotTo(gomega.ContainElement(session.ID))
			gomega.Expect(strings.Join(report.SkippedSessions(), ",")).To(gomega.ContainSubstring(session.ID))
		})

		ginkgo.It("refuses spawn options an interactive PTY child cannot honour", func() {
			s := newTestSupervisor()
			_, err := s.Spawn(context.Background(), SpawnOptions{
				Cwd:         ginkgo.GinkgoT().TempDir(),
				Multiplexer: MultiplexerTmux,
				Policy:      "/some/policy.yaml",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(errors.Is(err, ErrInvalidSpawnOptions)).To(gomega.BeTrue())
		})
	})
})
