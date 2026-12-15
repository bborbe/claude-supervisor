// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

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
})
