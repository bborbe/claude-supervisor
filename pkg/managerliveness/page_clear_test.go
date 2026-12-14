// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// pageClearCall records one ClearStanddownFields invocation.
type pageClearCall struct {
	kind    string
	vault   string
	subject string
}

// recordingPageClearer records the calls the resume and clear-standdown paths
// make, and returns whatever reasons the test injects.
type recordingPageClearer struct {
	calls   []pageClearCall
	reasons []string
}

func (c *recordingPageClearer) ClearStanddownFields(
	_ context.Context, kind, vault, subject string,
) []string {
	c.calls = append(c.calls, pageClearCall{kind: kind, vault: vault, subject: subject})
	return c.reasons
}

var _ = ginkgo.Describe("the page clear on resume and clear-standdown", func() {
	var (
		ctx    context.Context
		state  string
		vault  string
		env    map[string]string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
		pages  *recordingPageClearer
		runner *managerliveness.Runner
	)
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		state = ginkgo.GinkgoT().TempDir()
		vault = ginkgo.GinkgoT().TempDir()
		env = map[string]string{"MANAGER_LIVENESS_STATE_DIR": state}
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		pages = &recordingPageClearer{}
		runner = managerliveness.NewRunner(stdout, stderr)
		runner.Config = managerliveness.ConfigFromEnv(func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		})
		runner.Getenv = func(name string) string { return env[name] }
		runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(baseNow, 0))
		})
		runner.Workers = fakeWorkers{known: true}
		runner.Registrar = managerliveness.NewFileFleetRegistrar(filepath.Join(state, "wm"))
		runner.Pages = pages
	})

	ginkgo.It("clears the page on --arm --resume, with the branch's kind and the vault", func() {
		code := runner.Run(ctx, []string{
			"--arm", "--resume", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.Equal([]pageClearCall{
			{kind: "goal", vault: vault, subject: "My Goal"},
		}))
		gomega.Expect(stdout.String()).To(gomega.Equal("armed goal--my-goal interval=900s resumed\n"))
	})

	ginkgo.It("reports UNARMED and keeps the marker when the page clear is refused on resume", func() {
		pages.reasons = []string{"running: write refused"}
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--arm", "--resume", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout.String()).To(gomega.Equal("armed goal--my-goal interval=900s resumed\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"refused: page not cleared (running: write refused) — the subject would still read stopped"))
		// The page goes first, so a refused clear must leave the marker for a retry.
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("writes no page field on a plain --arm", func() {
		code := runner.Run(ctx, []string{
			"--arm", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("clears the page on --clear-standdown", func() {
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.Equal([]pageClearCall{
			{kind: "goal", vault: vault, subject: "My Goal"},
		}))
	})

	ginkgo.It("keeps the marker when --clear-standdown cannot clear the page", func() {
		pages.reasons = []string{"stopped: write refused"}
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"page not cleared (stopped: write refused) — the subject still reads stopped"))
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("reads STOPPED, not OK, when the page says stopped and the marker is gone", func() {
		page := filepath.Join(vault, "24 Goals", "Probe Goal.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(page), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(page, []byte("---\nstopped: true\nstop_date: 2026-12-13T18:57:24+01:00\n---\n"),
			0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("STOPPED\tgoal--probe-goal\t"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("page says stopped (no marker)"))
	})

	ginkgo.It("leaves --state unchanged when the marker and the page agree", func() {
		page := filepath.Join(vault, "24 Goals", "Probe Goal.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(page), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(page, []byte("---\nstopped: true\n---\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.stopped"), []byte("x"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("STOPPED\tgoal--probe-goal\t"))
	})

	ginkgo.It("passes no --vault to vault-cli, whose flag takes a name not the root path", func() {
		dir := ginkgo.GinkgoT().TempDir()
		out := filepath.Join(dir, "argv.log")
		script := filepath.Join(dir, "vault-cli-fake")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >> "+out+"\n"), 0o755)).
			To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).To(gomega.BeEmpty())
		raw, err := os.ReadFile(out)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.Equal(
			"goal\nclear\nMy Goal\nrunning\n" +
				"goal\nclear\nMy Goal\nstopped\n" +
				"goal\nclear\nMy Goal\nstop_date\n"))
	})

	ginkgo.It("fails loudly when vault-cli is missing, never as a silent no-op", func() {
		reasons := managerliveness.VaultCLIPageClearer{Binary: "/nonexistent/vault-cli"}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).To(gomega.ContainElement("vault-cli not found on PATH"))
	})

	ginkgo.It("treats a page that does not exist as absent, not a failed write", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "vault-cli-missing-page")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\necho 'Error: not found in any vault (tried: private-personal)' >&2\nexit 1\n"),
			0o755)).To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "Missing Goal")
		gomega.Expect(reasons).To(gomega.BeEmpty())
	})
})
